// Package outbox holds every write outside Zunft until an engineer acks it (D14), then carries
// it out as the bot. Agents only propose; nothing here runs without a human decision.
package outbox

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/engineer"
	"zunft/internal/githubapp"
	"zunft/internal/runs"
)

// Item is one write waiting for, or done after, an ack.
type Item struct {
	ID          uuid.UUID  `json:"id"`
	Kind        string     `json:"kind" enum:"push_change_set,post_review"`
	Status      string     `json:"status" enum:"pending,acked,running,done,failed,rejected,superseded"`
	Title       string     `json:"title" doc:"What the ack does"`
	Subject     string     `json:"subject" doc:"What it's about, e.g. the ticket's title"`
	Target      string     `json:"target" doc:"Where it writes, e.g. the repository"`
	ChangeSetID *uuid.UUID `json:"changeSetId"`
	WorkItemID  *uuid.UUID `json:"workItemId"`
	// A review to post: the review, and the review request (a person's pull request) it's for.
	ReviewID        *uuid.UUID `json:"reviewId,omitempty"`
	ReviewRequestID *uuid.UUID `json:"reviewRequestId,omitempty"`
	// ChecksFix: the change fixes the failing checks of the ticket's pull request (step 5b).
	ChecksFix *ChecksFix `json:"checksFix,omitempty"`
	// ApprovedOnGitHub: Zunft acked the fix itself, because this person approved the pull request
	// on GitHub (D98).
	ApprovedOnGitHub string     `json:"approvedOnGitHub,omitempty" doc:"GitHub login of the person whose approval let Zunft push without an ack (D98)"`
	FindingID        *uuid.UUID `json:"findingId,omitempty" doc:"The finding the ticket is made from: acking acknowledges it"`
	Automatic        bool       `json:"automatic" doc:"Zunft made the ticket from the finding on its own (D95)"`
	RunID            *uuid.UUID `json:"runId"`
	CreatedAt        time.Time  `json:"createdAt"`
	DecidedBy        string     `json:"decidedBy" doc:"Who acked or rejected it"`
	DecidedAt        *time.Time `json:"decidedAt"`
	Reason           string     `json:"reason" doc:"Why it was rejected"`
	Result           string     `json:"result"`
	Error            string     `json:"error"`
	Attempts         int        `json:"attempts"`
	FinishedAt       *time.Time `json:"finishedAt"`
}

// ChecksFix is the pull request whose failing checks a change fixes, and which failed.
type ChecksFix struct {
	PullID uuid.UUID `json:"pullId"`
	Number int       `json:"number"`
	URL    string    `json:"url"`
	Checks []string  `json:"checks"`
}

// Enqueuer starts carrying out an acked item, in the transaction of the ack.
type Enqueuer interface {
	EnqueueOutbox(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
}

// Pusher pushes a change set's branch to its repository. With a lease, only if the branch is
// still at that commit there: a follow-up fix never pushes over someone else's commits.
type Pusher interface {
	Push(ctx context.Context, repo runs.Repo, cs engineer.ChangeSet, bundle []byte, lease string) (string, error)
}

type Service struct {
	pool     *pgxpool.Pool
	q        *dbq.Queries
	runs     *runs.Service
	engineer *engineer.Service
	queue    Enqueuer
	push     Pusher
	log      *slog.Logger
	// github is the App, for repositories on GitHub; baseURL links back to Zunft (step 5b).
	github  *githubapp.App
	baseURL string
}

// WithGitHub opens a draft pull request after each push to a repository the App is installed
// on, linking back to Zunft at baseURL.
func (s *Service) WithGitHub(app *githubapp.App, baseURL string) {
	s.github, s.baseURL = app, strings.TrimRight(baseURL, "/")
}

func New(pool *pgxpool.Pool, ag agents.Set, queue Enqueuer, push Pusher, log *slog.Logger) *Service {
	return &Service{pool: pool, q: dbq.New(pool), runs: ag.Runs, engineer: ag.Engineer, queue: queue, push: push, log: log}
}

func (s *Service) itemFrom(ctx context.Context, o dbq.OutboxItem) Item {
	it := Item{
		ID: o.ID, Kind: o.Kind, Status: o.Status, Title: o.Title, Target: o.Target, ChangeSetID: o.ChangeSetID,
		WorkItemID: o.WorkItemID, RunID: o.RunID, CreatedAt: o.CreatedAt, DecidedAt: o.DecidedAt, Reason: o.Reason,
		Result: o.Result, Error: o.Error, Attempts: int(o.Attempts), FinishedAt: o.FinishedAt,
	}
	if o.DecidedBy != nil {
		if u, err := s.q.GetUser(ctx, *o.DecidedBy); err == nil {
			it.DecidedBy = u.DisplayName
		}
	}
	it.ReviewID, it.ReviewRequestID, it.ApprovedOnGitHub = o.ReviewID, o.ReviewRequestID, o.ApprovedOnGithub
	if o.ReviewRequestID != nil {
		if rr, err := s.q.GetReviewRequest(ctx, *o.ReviewRequestID); err == nil {
			it.Subject = rr.Title
		}
	}
	if o.RunID != nil && o.Kind == "push_change_set" {
		if c, err := s.q.CheckForRun(ctx, o.RunID); err == nil {
			if pr, err := s.q.GetPullRequest(ctx, c.PullRequestID); err == nil {
				var failures []struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(c.Failures, &failures)
				it.ChecksFix = &ChecksFix{PullID: pr.ID, Number: int(pr.Number), URL: pr.Url, Checks: []string{}}
				for _, f := range failures {
					it.ChecksFix.Checks = append(it.ChecksFix.Checks, f.Name)
				}
			}
		}
	}
	if o.WorkItemID != nil {
		if w, err := s.q.GetWorkItem(ctx, *o.WorkItemID); err == nil {
			it.Subject, it.FindingID, it.Automatic = w.Title, w.FindingID, w.FindingID != nil && w.CreatedBy == nil
		}
	}
	return it
}

// ErrNotLatest: the ticket has a newer change set, so this one isn't proposed.
var ErrNotLatest = errors.New("the ticket has a newer change set")

// ProposeChangeSet proposes pushing a checked change set, the latest of its ticket. It
// supersedes older pending proposals for the same ticket; proposing twice returns the first.
func (s *Service) ProposeChangeSet(ctx context.Context, cs engineer.ChangeSet) (Item, error) {
	if cs.Status != "ready" {
		return Item{}, fmt.Errorf("change set %s is %s, not ready", cs.ID, cs.Status)
	}
	latest, err := s.q.LatestChangeSetForWorkItem(ctx, cs.WorkItemID)
	if err != nil {
		return Item{}, err
	}
	if latest.ID != cs.ID {
		return Item{}, ErrNotLatest
	}
	tc, err := s.engineer.ChangeSetToCheck(ctx, cs.ID)
	if err != nil {
		return Item{}, err
	}
	var out Item
	created := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.InsertOutboxItem(ctx, dbq.InsertOutboxItemParams{
			Kind: "push_change_set", Title: fmt.Sprintf("Push %s to %s", cs.Branch, pushTargets(tc)), Target: tc.Repo.Name,
			ChangeSetID: &cs.ID, WorkItemID: &cs.WorkItemID, RunID: &cs.RunID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			o, err = q.OutboxItemForChangeSet(ctx, &cs.ID) // proposed already
			out = s.itemFrom(ctx, o)
			return err
		}
		if err != nil {
			return err
		}
		if _, err := q.SupersedeOutboxItems(ctx, dbq.SupersedeOutboxItemsParams{WorkItemID: &cs.WorkItemID, Keep: o.ID}); err != nil {
			return err
		}
		out, created = s.itemFrom(ctx, o), true
		return core.WriteAudit(ctx, q, core.SystemActor(), "outbox.propose", o.ID.String(), map[string]any{"title": o.Title})
	})
	if err != nil || !created || out.ChecksFix == nil {
		return out, err
	}
	// A fix for failing checks of a pull request a person approved on GitHub: maybe no ack (D98).
	acked, err := s.autoAck(ctx, out, cs)
	if err != nil {
		s.log.Warn("outbox: pushing without an ack", "item", out.ID, "err", err)
		return out, nil // it waits for an ack
	}
	if acked != nil {
		return *acked, nil
	}
	return out, nil
}

// MaxAutoPushes is how many follow-up fixes Zunft pushes onto a pull request without an ack,
// because a person approved it on GitHub (D98, decided 2026-12-11).
const MaxAutoPushes = 3

// autoAck acks a follow-up fix for failing checks itself when a person's approval of the pull
// request stands on GitHub, the branch is still at the commit that failed, and fewer than
// MaxAutoPushes fixes went that way. Otherwise the fix waits for an ack.
func (s *Service) autoAck(ctx context.Context, it Item, cs engineer.ChangeSet) (*Item, error) {
	if s.github == nil {
		return nil, nil
	}
	c, err := s.q.CheckForRun(ctx, &cs.RunID)
	if err != nil {
		return nil, err
	}
	pr, err := s.q.GetPullRequest(ctx, c.PullRequestID)
	if err != nil || pr.State != "open" || pr.AutoPushes >= MaxAutoPushes {
		return nil, err
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return nil, err
	}
	r, ok := s.github.Covers(repo.Remote)
	if !ok {
		return nil, nil
	}
	// What GitHub says now, not what the webhooks said.
	live, err := s.github.Pull(ctx, r, int(pr.Number))
	if err != nil || live.State != "open" || live.HeadSHA != c.HeadSha || cs.BaseSHA != c.HeadSha {
		return nil, err
	}
	approver, err := s.github.Approval(ctx, r, int(pr.Number))
	if err != nil || approver == "" {
		return nil, err
	}
	var out *Item
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.CountAutoPush(ctx, dbq.CountAutoPushParams{ID: pr.ID, MaxPushes: MaxAutoPushes})
		if errors.Is(err, pgx.ErrNoRows) {
			return errAlreadyDecided // the last one went meanwhile
		}
		if err != nil {
			return err
		}
		o, err := q.AutoAckOutboxItem(ctx, dbq.AutoAckOutboxItemParams{ID: it.ID, ApprovedOnGithub: approver})
		if errors.Is(err, pgx.ErrNoRows) {
			return errAlreadyDecided // an engineer was quicker
		}
		if err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, githubActor, "outbox.ack", o.ID.String(), map[string]any{
			"title": o.Title, "approvedOnGitHub": approver, "withoutAck": n, "of": MaxAutoPushes,
		}); err != nil {
			return err
		}
		v := s.itemFrom(ctx, o)
		out = &v
		return s.queue.EnqueueOutbox(ctx, tx, o.ID)
	})
	if errors.Is(err, errAlreadyDecided) {
		return nil, nil
	}
	return out, err
}

// Approved is told that a person approved one of Zunft's pull requests on GitHub: a fix for its
// failing checks that waits in the Inbox goes without an ack, if it may (D98).
func (s *Service) Approved(ctx context.Context, pullID uuid.UUID) (*Item, error) {
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if err != nil || pr.WorkItemID == nil {
		return nil, err
	}
	o, err := s.q.PendingPushForWorkItem(ctx, pr.WorkItemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it := s.itemFrom(ctx, o)
	if it.ChecksFix == nil || it.ChecksFix.PullID != pr.ID || o.ChangeSetID == nil {
		return nil, nil
	}
	cs, err := s.engineer.ChangeSet(ctx, *o.ChangeSetID)
	if err != nil {
		return nil, err
	}
	return s.autoAck(ctx, it, cs)
}

var errAlreadyDecided = errors.New("decided already")

// githubActor acks follow-up fixes a person's approval on GitHub covers (D98).
var githubActor = core.Actor{Kind: "system", ID: "github", Name: "GitHub approval"}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (Item, error) {
	o, err := s.q.GetOutboxItem(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, core.ErrNotFound
	}
	return s.itemFrom(ctx, o), err
}

// ForChangeSet returns the item for a change set, if one was proposed.
func (s *Service) ForChangeSet(ctx context.Context, changeSetID uuid.UUID) (*Item, error) {
	o, err := s.q.OutboxItemForChangeSet(ctx, &changeSetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it := s.itemFrom(ctx, o)
	return &it, nil
}

// ForReview returns the item that posts a review, if one was proposed.
func (s *Service) ForReview(ctx context.Context, reviewID uuid.UUID) (*Item, error) {
	o, err := s.q.OutboxItemForReview(ctx, &reviewID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it := s.itemFrom(ctx, o)
	return &it, nil
}

// List returns items, newest first; status "" lists all.
func (s *Service) List(ctx context.Context, status string, limit int) ([]Item, error) {
	var st *string
	if status != "" {
		st = &status
	}
	rows, err := s.q.ListOutboxItems(ctx, dbq.ListOutboxItemsParams{Status: st, MaxRows: int32(min(max(limit, 1), 200))})
	out := make([]Item, len(rows))
	for i, o := range rows {
		out[i] = s.itemFrom(ctx, o)
	}
	return out, err
}

func (s *Service) CountPending(ctx context.Context) (int, error) {
	n, err := s.q.CountPendingOutbox(ctx)
	return int(n), err
}

// Ack approves an item and queues it; a failed item can be acked again.
func (s *Service) Ack(ctx context.Context, by core.User, id uuid.UUID) (Item, error) {
	var out Item
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.DecideOutboxItem(ctx, dbq.DecideOutboxItemParams{ID: id, Status: "acked", DecidedBy: &by.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("This item doesn't wait for an ack.")
		}
		if err != nil {
			return err
		}
		out = s.itemFrom(ctx, o)
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "outbox.ack", id.String(), map[string]any{"title": o.Title}); err != nil {
			return err
		}
		// A change that fixes a finding: whoever acks it takes the finding on (D95).
		if out.FindingID != nil {
			n, err := q.AcknowledgeNewFinding(ctx, dbq.AcknowledgeNewFindingParams{ID: *out.FindingID, DecidedBy: &by.ID})
			if err != nil {
				return err
			}
			if n > 0 {
				if err := core.WriteAudit(ctx, q, core.UserActor(by), "finding.acknowledged", out.FindingID.String(), map[string]any{"outbox": id}); err != nil {
					return err
				}
			}
		}
		return s.queue.EnqueueOutbox(ctx, tx, id)
	})
	return out, err
}

// Reject declines an item, with a short reason that feeds back into tuning the agents.
func (s *Service) Reject(ctx context.Context, by core.User, id uuid.UUID, reason string) (Item, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 1000 {
		return Item{}, core.Invalid("A reason of 1 to 1000 characters is required.")
	}
	var out Item
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.DecideOutboxItem(ctx, dbq.DecideOutboxItemParams{ID: id, Status: "rejected", DecidedBy: &by.ID, Reason: reason})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("This item doesn't wait for an ack.")
		}
		if err != nil {
			return err
		}
		out = s.itemFrom(ctx, o)
		return core.WriteAudit(ctx, q, core.UserActor(by), "outbox.reject", id.String(), map[string]any{"title": o.Title, "reason": reason})
	})
	return out, err
}

// Execute carries out an acked item. An error asks for another attempt; on the last attempt
// the item fails with the error instead.
func (s *Service) Execute(ctx context.Context, id uuid.UUID, lastAttempt bool) error {
	o, err := s.q.StartOutboxItem(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // done, rejected or superseded meanwhile
	}
	if err != nil {
		return err
	}
	result, err := s.perform(ctx, o)
	if err != nil && !lastAttempt {
		s.log.Warn("outbox: attempt failed, retrying", "item", id, "err", err)
		return err
	}
	status, msg := "done", ""
	if err != nil {
		status, msg = "failed", err.Error()
	}
	bg := context.WithoutCancel(ctx)
	if _, ferr := s.q.FinishOutboxItem(bg, dbq.FinishOutboxItemParams{ID: id, Status: status, Result: result, Error: msg}); ferr != nil {
		return ferr
	}
	if werr := core.WriteAudit(bg, s.q, core.SystemActor(), "outbox."+status, id.String(), map[string]any{"result": result, "error": msg}); werr != nil {
		s.log.Warn("outbox: audit", "item", id, "err", werr)
	}
	return nil
}

func (s *Service) perform(ctx context.Context, o dbq.OutboxItem) (string, error) {
	switch o.Kind {
	case "push_change_set":
		if o.ChangeSetID == nil {
			return "", errors.New("the item has no change set")
		}
		tc, err := s.engineer.ChangeSetToCheck(ctx, *o.ChangeSetID)
		if err != nil {
			return "", err
		}
		if tc.ChangeSet.Status != "ready" {
			return "", fmt.Errorf("the change set is %s, not ready", tc.ChangeSet.Status)
		}
		// A follow-up fix for failing checks goes on top of the commit that failed, and only
		// while the branch is still there (D97, D98).
		lease := ""
		if c, err := s.q.CheckForRun(ctx, &tc.ChangeSet.RunID); err == nil {
			lease = c.HeadSha
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		// The ticket's repository, then each other one the change spans (D92): one ack, all of
		// them; a retry pushes the same commits again.
		all := []engineer.ToCheck{}
		if len(tc.Bundle) > 0 {
			all = append(all, engineer.ToCheck{ChangeSet: tc.ChangeSet, Repo: tc.Repo, Bundle: tc.Bundle})
		}
		for _, p := range tc.Repos {
			part := tc.ChangeSet
			part.Branch, part.BaseSHA, part.HeadSHA = p.Part.Branch, p.Part.BaseSHA, p.Part.HeadSHA
			all = append(all, engineer.ToCheck{ChangeSet: part, Repo: p.Repo, Bundle: p.Bundle})
		}
		var names []string
		for _, one := range all {
			names = append(names, one.Repo.Name)
		}
		var results []string
		for i, one := range all {
			l := ""
			if one.Repo.ID == tc.Repo.ID {
				l = lease
			}
			result, err := s.push.Push(ctx, one.Repo, one.ChangeSet, one.Bundle, l)
			if err != nil {
				return strings.Join(append(results, result), " "), err
			}
			results = append(results, result)
			pr, err := s.pullFor(ctx, o, one, names[:i:i], names[i+1:])
			if err != nil {
				return "", fmt.Errorf("pushed to %s, but the pull request: %w", one.Repo.Name, err)
			}
			if pr != "" {
				results = append(results, pr)
			}
		}
		return strings.Join(results, " "), nil
	case "post_review":
		return s.postReview(ctx, o)
	}
	return "", fmt.Errorf("unknown kind %q", o.Kind)
}

var commitLike = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// pullFor opens or updates the pull request for a pushed change in a repository the GitHub App
// covers; nothing for others. before and after name the change's other repositories (D92).
func (s *Service) pullFor(ctx context.Context, o dbq.OutboxItem, tc engineer.ToCheck, before, after []string) (string, error) {
	if s.github == nil {
		return "", nil
	}
	r, ok := s.github.Covers(tc.Repo.Remote)
	if !ok {
		return "", nil
	}
	pr, err := s.openPull(ctx, o, tc, r, append(append([]string{}, before...), after...))
	if errors.Is(err, githubapp.ErrNotInstalled) {
		return "", nil
	}
	return pr, err
}

// openPull opens a draft pull request for a pushed change set, naming the engineer who acked it
// (D34), or tells the open one what changed.
func (s *Service) openPull(ctx context.Context, o dbq.OutboxItem, tc engineer.ToCheck, r githubapp.Repo, others []string) (string, error) {
	it := s.itemFrom(ctx, o)
	wi, err := s.engineer.WorkItem(ctx, tc.ChangeSet.WorkItemID)
	if err != nil {
		return "", err
	}
	base := wi.Base
	if commitLike.MatchString(base) || tc.Repo.ID != wi.Repo.ID {
		// Another repository's change (D92) starts from its default branch.
		base = tc.Repo.DefaultBranch
	}
	cs := tc.ChangeSet
	pr, created, err := s.github.OpenDraft(ctx, r, cs.Branch, base, wi.Title, s.pullBody(wi, cs, it.DecidedBy, others))
	if err != nil {
		return "", err
	}
	if !created {
		msg := fmt.Sprintf("Zunft pushed a new version of this change (%s); %s approved it in Zunft.", short(cs.HeadSHA), it.DecidedBy)
		if it.ChecksFix != nil {
			msg = fmt.Sprintf("Zunft pushed a fix for the failing checks %s (%s); %s approved it in Zunft.",
				strings.Join(it.ChecksFix.Checks, ", "), short(cs.HeadSHA), it.DecidedBy)
			if it.ApprovedOnGitHub != "" {
				n := 0
				if p, err := s.q.GetPullRequest(ctx, it.ChecksFix.PullID); err == nil {
					n = int(p.AutoPushes)
				}
				msg = fmt.Sprintf("Zunft pushed a fix for the failing checks %s (%s) without an ack in Zunft, because @%s approved "+
					"this pull request: %d of at most %d such fixes. Later ones wait for an engineer in Zunft.",
					strings.Join(it.ChecksFix.Checks, ", "), short(cs.HeadSHA), it.ApprovedOnGitHub, n, MaxAutoPushes)
			}
		}
		if cs.Summary != "" {
			msg += "\n\n" + quote(cs.Summary)
		}
		if err := s.github.Comment(ctx, r, pr.Number, msg); err != nil {
			return "", err
		}
	}
	state := "open"
	if pr.State != "open" {
		state = map[bool]string{true: "merged", false: "closed"}[pr.Merged]
	}
	if _, err := s.q.UpsertPullRequest(ctx, dbq.UpsertPullRequestParams{
		RepoID: tc.Repo.ID, Number: int32(pr.Number), Url: pr.URL, Title: pr.Title, HeadBranch: pr.Head, BaseBranch: pr.Base,
		HeadSha: cs.HeadSHA, State: state, Draft: pr.Draft, Author: pr.Author, WorkItemID: &wi.ID,
	}); err != nil {
		return "", err
	}
	if created {
		return fmt.Sprintf("Opened draft pull request #%d: %s", pr.Number, pr.URL), nil
	}
	return fmt.Sprintf("Updated pull request #%d: %s", pr.Number, pr.URL), nil
}

// pullBody describes Zunft's change for the people on GitHub: the task, what the Engineer did,
// its tests, and who approved pushing it.
func (s *Service) pullBody(wi engineer.WorkItem, cs engineer.ChangeSet, by string, others []string) string {
	var b strings.Builder
	if d := strings.TrimSpace(wi.Description); d != "" {
		b.WriteString(clip(d, 6000) + "\n\n")
	}
	if len(others) > 0 {
		fmt.Fprintf(&b, "This change goes together with Zunft's changes on the same branch in %s: they were approved together and belong merged together.\n\n", strings.Join(others, ", "))
	}
	if cs.Summary != "" {
		b.WriteString("### What Zunft's Engineer did\n\n" + clip(cs.Summary, 4000) + "\n\n")
	}
	if cs.TestCommand != "" && cs.TestExit != nil {
		fmt.Fprintf(&b, "Tests: `%s` exited with %d in Zunft's sandbox.\n\n", cs.TestCommand, *cs.TestExit)
	}
	task := strings.NewReplacer("[", "(", "]", ")").Replace(wi.Title)
	if s.baseURL != "" {
		task = fmt.Sprintf("[%s](%s/work/tasks/%s)", task, s.baseURL, wi.ID)
	}
	fmt.Fprintf(&b, "---\nMade by Zunft's Engineer for the task %s. %s approved pushing it in Zunft. "+
		"Each approved change of the task replaces this branch.", task, cmp.Or(by, "An engineer"))
	return b.String()
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func quote(s string) string {
	return "> " + strings.ReplaceAll(clip(s, 4000), "\n", "\n> ")
}

// clip shortens s to at most n bytes, on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// pushTargets names the repositories a change set's push goes to: its ticket's, and the others
// it spans (D92).
func pushTargets(tc engineer.ToCheck) string {
	var names []string
	if len(tc.Bundle) > 0 {
		names = append(names, tc.Repo.Name)
	}
	for _, p := range tc.Repos {
		names = append(names, p.Repo.Name)
	}
	switch len(names) {
	case 0:
		return tc.Repo.Name
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
