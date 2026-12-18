// Package outbox holds every write outside Zunft until an engineer acks it (D14), then carries
// it out as the bot. Agents only propose; nothing here runs without a human decision.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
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
	"zunft/internal/enum"
	"zunft/internal/gfm"
	"zunft/internal/githubapp"
	"zunft/internal/pipeline"
	"zunft/internal/runs"
)

// Item is one write waiting for, or done after, an ack.
type Item struct {
	ID          uuid.UUID         `json:"id"`
	Kind        enum.OutboxKind   `json:"kind" enum:"push_change_set,post_review"`
	Status      enum.OutboxStatus `json:"status" enum:"pending,acked,running,done,failed,rejected,superseded,withdrawn"`
	Title       string            `json:"title" doc:"What the ack does"`
	Subject     string            `json:"subject" doc:"What it's about, e.g. the task's title"`
	Target      string            `json:"target" doc:"Where it writes, e.g. the repository"`
	ChangeSetID *uuid.UUID        `json:"changeSetId"`
	WorkItemID  *uuid.UUID        `json:"workItemId"`
	// A review to post: the review, and the review request (a person's pull request) it's for.
	ReviewID        *uuid.UUID `json:"reviewId,omitempty"`
	ReviewRequestID *uuid.UUID `json:"reviewRequestId,omitempty"`
	// ChecksFix: the change fixes the failing checks of the ticket's pull request (step 5b).
	ChecksFix *ChecksFix `json:"checksFix,omitempty"`
	// WithoutAck: Zunft acked it itself. A push is a fix for the failing checks of the task's
	// pull request (ChecksFix), or else a rebase of its branch, of the few Zunft pushes on its
	// own (D140). A review replaces the one an engineer acked for the same pull request (D146).
	WithoutAck bool `json:"withoutAck" doc:"Zunft acked it itself: a push that is a fix for failing checks or a rebase of a branch only Zunft pushed to, of the few it pushes on its own (D140); or a review of new commits that replaces the review an engineer acked for the pull request (D146)"`
	// OpenPullURL: the change is pushed and waits for a person to open its pull request there, so
	// that they are its author (D124).
	OpenPullURL string     `json:"openPullUrl,omitempty" doc:"Where a person opens the pull request for the pushed change: the code host's form, filled in. Empty where Zunft opened it, one was open already, or there is none to open"`
	FindingID   *uuid.UUID `json:"findingId,omitempty" doc:"The finding the task is made from: acking acknowledges it"`
	Automatic   bool       `json:"automatic" doc:"Zunft made the task from the finding on its own (D95)"`
	RunID       *uuid.UUID `json:"runId"`
	CreatedAt   time.Time  `json:"createdAt"`
	DecidedBy   string     `json:"decidedBy" doc:"Who acked or rejected it"`
	DecidedAt   *time.Time `json:"decidedAt"`
	Reason      string     `json:"reason" doc:"Why it was rejected or withdrawn"`
	Result      string     `json:"result"`
	Error       string     `json:"error"`
	Attempts    int        `json:"attempts"`
	FinishedAt  *time.Time `json:"finishedAt"`
	// movedTo: where the branch was found when someone else had pushed to it, so that the push
	// was refused (D137) or taken back before its ack (D139).
	movedTo string
}

// ChecksFix is the pull request whose failing checks a change fixes, and which failed.
type ChecksFix struct {
	PullID uuid.UUID `json:"pullId"`
	Number int       `json:"number"`
	URL    string    `json:"url"`
	Checks []string  `json:"checks"`
	// NoLongerFails: the checks were run again since, and don't fail any more (D127). The fix
	// stays for a person to decide on: Zunft doesn't push it on its own.
	NoLongerFails bool `json:"noLongerFails" doc:"The checks were run again since and don't fail any more"`
}

// Enqueuer starts carrying out an acked item, in the transaction of the ack.
type Enqueuer interface {
	EnqueueOutbox(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
}

// Pusher pushes a change set's branch to its repository. With a lease, only if the branch is
// still at that commit there: Zunft never pushes over someone else's commits. A branch that
// isn't there any more fails with *Moved.
type Pusher interface {
	Push(ctx context.Context, repo runs.Repo, cs engineer.ChangeSet, bundle []byte, lease string) (string, error)
	// Moved says which of a repository's branches are no longer at the commit a waiting push
	// goes on top of (at: branch to that commit), with where each is now. One that is gone is
	// left out.
	Moved(ctx context.Context, repo runs.Repo, at map[string]string) (map[string]string, error)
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
	// appOpens: the App opens the pull requests itself, as its bot (D124).
	github   *githubapp.App
	baseURL  string
	appOpens bool
	// tell updates Zunft's comment on a pull request when the push of a fix or a rebase waits,
	// is carried out or ends otherwise (TellPulls).
	tell func(ctx context.Context, p PullPush, news PushNews)
}

// WithGitHub has each push to a repository the App is installed on followed by its pull request,
// which links back to Zunft at baseURL. A person opens it, from a form Zunft fills in, so they
// are its author and the repository's review rules ask someone else to review it; with appOpens
// the App opens a draft itself, as its bot (D124).
func (s *Service) WithGitHub(app *githubapp.App, baseURL string, appOpens bool) {
	s.github, s.baseURL, s.appOpens = app, strings.TrimRight(baseURL, "/"), appOpens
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
	it.ReviewID, it.ReviewRequestID, it.WithoutAck, it.OpenPullURL = o.ReviewID, o.ReviewRequestID, o.AutoAcked, o.OpenPullUrl
	it.movedTo = o.MovedTo
	if o.ReviewRequestID != nil {
		if rr, err := s.q.GetReviewRequest(ctx, *o.ReviewRequestID); err == nil {
			it.Subject = rr.Title
		}
	}
	if o.RunID != nil && o.Kind == enum.OutboxPushChangeSet {
		// Of the run the failure started, or one that continues it: a fix QA asked changes for
		// is still the fix.
		if c, err := s.engineer.ChecksFixed(ctx, *o.RunID); err == nil && c != nil {
			if pr, err := s.q.GetPullRequest(ctx, c.PullRequestID); err == nil {
				var failures []struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(c.Failures, &failures)
				it.ChecksFix = &ChecksFix{PullID: pr.ID, Number: int(pr.Number), URL: pr.Url, Checks: []string{}, NoLongerFails: c.Status != enum.CheckFailed}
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

// ErrNotLatest: the task has a newer change set, so this one isn't proposed.
var ErrNotLatest = errors.New("the task has a newer change set")

// ProposeChangeSet proposes pushing a checked change set, the latest of its ticket: it waits
// until no task of its case still waits to ship, so a case's decisions are proposed together
// (see proposeCaseChanges). A change whose own ticket has a pull request open was pushed before;
// a follow-up fix for it proposes as always (D98, D127). An item proposed already is returned,
// and proposing twice leaves the first standing. A push Zunft makes on its own goes without an ack
// at propose time (D140): the returned item may be acked already.
func (s *Service) ProposeChangeSet(ctx context.Context, cs engineer.ChangeSet) (Item, error) {
	if cs.Status != enum.ChangeSetReady {
		return Item{}, fmt.Errorf("change set %s is %s, not ready", cs.ID, cs.Status)
	}
	tc, err := s.engineer.ChangeSetToCheck(ctx, cs.ID)
	if err != nil {
		return Item{}, err
	}
	var out Item
	var replaced []uuid.UUID
	created := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		ok, err := s.proposeNow(ctx, q, cs)
		if err != nil {
			return err
		}
		if !ok {
			return nil // the push waits: nothing is proposed
		}
		out, created, replaced, err = s.proposeChangeSet(ctx, q, tc)
		return err
	})
	if err != nil || !created {
		return out, err
	}
	for _, id := range replaced {
		s.told(ctx, id, PushReplaced)
	}
	if acked := s.ackItself(ctx, out, cs); acked != nil {
		return *acked, nil
	}
	return out, nil
}

// proposeNow reports whether a change's push may be proposed now (pipeline.PushMayBeProposed):
// its case has no task still on its way to Ship, or the change's own ticket has a pull request
// open, so it is a fix on top of a pushed change (D98, D127). It takes the case's lock, so one
// run at a time decides where the case's pushes are proposed.
func (s *Service) proposeNow(ctx context.Context, q *dbq.Queries, cs engineer.ChangeSet) (bool, error) {
	wi, err := q.GetWorkItem(ctx, cs.WorkItemID)
	if err != nil {
		return false, err
	}
	if _, err := q.LockCase(ctx, wi.CaseID); err != nil {
		return false, err
	}
	tasks, err := s.engineer.CaseTasks(ctx, q, wi.CaseID)
	return err == nil && pipeline.PushMayBeProposed(tasks, cs.WorkItemID), err
}

// ProposeCaseChanges proposes the push of every ready change set of a task's case that has no
// item yet, in one transaction, once no task of the case still waits to ship: the case's ack
// decisions then appear together, whichever task was checked last (see proposeCaseChanges). A
// change set that isn't its ticket's latest any more is skipped.
func (s *Service) ProposeCaseChanges(ctx context.Context, workItemID uuid.UUID) error {
	wi, err := s.q.GetWorkItem(ctx, workItemID)
	if err != nil {
		return err
	}
	return s.proposeCaseChanges(ctx, wi.CaseID)
}

// ProposeWaitingChanges is the backstop for proposeCaseChanges: it proposes the pushes of every
// open case with a ready change that has no item, through proposeCaseChanges again. A case whose
// last task needed no change (nothing to check, so its worker never ran) is met here.
func (s *Service) ProposeWaitingChanges(ctx context.Context) error {
	ids, err := s.q.CasesAwaitingPush(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.proposeCaseChanges(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// proposeCaseChanges proposes a case's ready changes that have no item, in one transaction, once
// no task of it still waits to ship. A change whose own ticket has a pull request open was
// pushed before: a follow-up fix proposes even while the case waits (D98, D127). The case's lock
// is held, so one run at a time decides; a closed case's changes aren't proposed
// (ChangeSetsAwaitingPush); a change that isn't its ticket's latest any more is skipped. After
// the transaction, every push Zunft makes on its own is acked at propose time, as in
// ProposeChangeSet (D140).
func (s *Service) proposeCaseChanges(ctx context.Context, caseID uuid.UUID) error {
	var ack []struct {
		it Item
		cs engineer.ChangeSet
	}
	var replaced []uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.LockCase(ctx, caseID); err != nil {
			return err
		}
		tasks, err := s.engineer.CaseTasks(ctx, q, caseID)
		if err != nil {
			return err
		}
		ids, err := q.ChangeSetsAwaitingPush(ctx, caseID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			tc, err := s.engineer.ChangeSetToCheck(ctx, id)
			if err != nil {
				return err
			}
			// A change whose own ticket has a pull request open was pushed before: it proposes
			// as always, even while the case's other tasks wait (D98, D127). The rest wait until
			// no task of the case still ships, so the case's ack decisions come together.
			if !pipeline.PushMayBeProposed(tasks, tc.ChangeSet.WorkItemID) {
				continue // the case isn't through: this push waits
			}
			out, created, older, err := s.proposeChangeSet(ctx, q, tc)
			if err != nil && !errors.Is(err, ErrNotLatest) {
				return err
			}
			replaced = append(replaced, older...)
			if created {
				ack = append(ack, struct {
					it Item
					cs engineer.ChangeSet
				}{out, tc.ChangeSet})
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range replaced {
		s.told(ctx, id, PushReplaced)
	}
	// Production proposes through here, so a push Zunft makes on its own is acked at propose time
	// here too, not only in ProposeChangeSet (D140).
	for _, a := range ack {
		s.ackItself(ctx, a.it, a.cs)
	}
	return nil
}

// proposeChangeSet inserts the change set's push item in the caller's transaction: superseding older
// pending proposals for the same ticket, writing the audit that proposes it, and returning it
// with whether this call made it, and the proposals it replaced. A change set that isn't its
// ticket's latest isn't proposed (ErrNotLatest), and one proposed already is returned as is. The
// caller holds the case's lock.
func (s *Service) proposeChangeSet(ctx context.Context, q *dbq.Queries, tc engineer.ToCheck) (out Item, created bool, replaced []uuid.UUID, err error) {
	cs := tc.ChangeSet
	latest, err := q.LatestChangeSetForWorkItem(ctx, cs.WorkItemID)
	if err != nil {
		return Item{}, false, nil, err
	}
	if latest.ID != cs.ID {
		return Item{}, false, nil, ErrNotLatest
	}
	o, err := q.InsertOutboxItem(ctx, dbq.InsertOutboxItemParams{
		Kind: enum.OutboxPushChangeSet, Title: fmt.Sprintf("Push %s to %s", cs.Branch, tc.Repo.Name), Target: tc.Repo.Name,
		ChangeSetID: &cs.ID, WorkItemID: &cs.WorkItemID, RunID: &cs.RunID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		o, err = q.OutboxItemForChangeSet(ctx, &cs.ID) // proposed already
		return s.itemFrom(ctx, o), false, nil, err
	}
	if err != nil {
		return Item{}, false, nil, err
	}
	if replaced, err = q.SupersedeOutboxItems(ctx, dbq.SupersedeOutboxItemsParams{WorkItemID: &cs.WorkItemID, Keep: o.ID}); err != nil {
		return Item{}, false, nil, err
	}
	out = s.itemFrom(ctx, o)
	return out, true, replaced, core.WriteAudit(ctx, q, core.SystemActor(), "outbox.propose", o.ID.String(), map[string]any{"title": o.Title})
}

// After the ack of a task's change, Zunft keeps its pull request green and mergeable on its own
// (D140): a fix for the pull request's failing checks (D97), and a rebase of a branch that
// can't be merged any more (D133), are pushed without another ack. At most MaxAutoPushes per
// pull request, so that a loop of failing fixes doesn't run unattended; each is told on the pull
// request, in the comment Zunft keeps there. Every one is checked and reviewed by QA like any
// change, and goes only onto the commit it starts from.

// MaxAutoPushes is how many pushes Zunft makes onto a pull request without an ack: fixes for
// failing checks and rebases together (D140).
const MaxAutoPushes = 3

// ackItself acks the push just proposed if it is one Zunft makes on its own. It returns the
// acked item, or nil when the push waits for an ack like any other: then the pull request of a
// fix or a rebase is told that it waits (D141).
func (s *Service) ackItself(ctx context.Context, it Item, cs engineer.ChangeSet) *Item {
	acked, err := s.autoAck(ctx, it, cs)
	if err != nil {
		s.log.Warn("outbox: pushing without an ack", "item", it.ID, "err", err)
		acked = nil // it waits for an ack
	}
	if acked == nil {
		s.told(ctx, it.ID, PushWaits)
	}
	return acked
}

// autoAck acks a push itself when its change is a fix for the failing checks of the task's pull
// request, or a rebase of its branch, the pull request is open and fewer than MaxAutoPushes
// went that way. GitHub is asked at that moment: the branch must still be at the commit the
// change goes on top of. For a fix, a check must still fail there (D127): one that was run
// again and passed gets no fix pushed unasked. For a rebase, which replaces the branch's
// commits, every one of them must be Zunft's. Otherwise the push waits for an ack.
func (s *Service) autoAck(ctx context.Context, it Item, cs engineer.ChangeSet) (*Item, error) {
	if s.github == nil || it.Kind != enum.OutboxPushChangeSet || cs.BundleSize == 0 {
		return nil, nil
	}
	check, err := s.engineer.ChecksFixed(ctx, cs.RunID)
	if err != nil {
		return nil, err
	}
	conflict, err := s.engineer.Rebased(ctx, cs.RunID)
	if err != nil {
		return nil, err
	}
	var pullID uuid.UUID
	onto := ""
	switch {
	case check != nil:
		if check.Status != enum.CheckFailed || cs.BaseSHA != check.HeadSha {
			return nil, nil
		}
		pullID, onto = check.PullRequestID, check.HeadSha
	case conflict != nil:
		pullID, onto = conflict.PullRequestID, conflict.HeadSha
	default:
		return nil, nil
	}
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if err != nil || pr.State != enum.PullOpen || pr.AutoPushes >= MaxAutoPushes || pr.WorkItemID == nil || *pr.WorkItemID != cs.WorkItemID {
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
	if err != nil || live.State != "open" || live.HeadSHA != onto {
		return nil, err
	}
	if check != nil {
		// A check still fails there, as GitHub says now: one that was run again since Zunft's
		// last look, or is running again, gets no fix pushed unasked (D127).
		checks, err := s.github.Checks(ctx, r, onto)
		if err != nil || !slices.ContainsFunc(checks, githubapp.CheckRun.Failed) {
			return nil, err
		}
	} else if own, err := s.engineer.OnlyZunftPushed(ctx, cs.WorkItemID, onto); err != nil || !own {
		// Someone else's commit is on the branch, under Zunft's: replacing it is for a person
		// to decide.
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
		o, err := q.AutoAckOutboxItem(ctx, it.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errAlreadyDecided // an engineer was quicker
		}
		if err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, core.SystemActor(), "outbox.ack", o.ID.String(), map[string]any{
			"title": o.Title, "withoutAck": n, "of": MaxAutoPushes, "rebase": conflict != nil, "pullRequest": pr.Number,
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

// OwnPushes lists the pushes Zunft made for a task without an ack, oldest first (D140).
func (s *Service) OwnPushes(ctx context.Context, workItemID uuid.UUID) ([]PullPush, error) {
	rows, err := s.q.OwnPushesOfWorkItem(ctx, &workItemID)
	if err != nil {
		return nil, err
	}
	var out []PullPush
	for _, o := range rows {
		p, err := s.pullPush(ctx, o)
		if err != nil {
			return nil, err
		}
		if p != nil {
			out = append(out, *p)
		}
	}
	return out, nil
}

var errAlreadyDecided = errors.New("decided already")

// PushNews is what became of the push of a fix or a rebase, as its pull request is told.
type PushNews int

const (
	// PushWaits: it was proposed and waits for an engineer's ack.
	PushWaits PushNews = iota
	// PushDone: it was carried out, acked by an engineer or by Zunft itself.
	PushDone
	// PushFailed: carrying it out failed.
	PushFailed
	// PushDropped: an engineer rejected it, and the change ends there.
	PushDropped
	// PushSentBack: an engineer sent it back to the Engineer with input.
	PushSentBack
	// PushTakenBack: someone else pushed to its branch while it waited (D139).
	PushTakenBack
	// PushReplaced: a newer change of the task replaced it while it waited.
	PushReplaced
)

// WhyWaits is why a push that Zunft could have made on its own waits for an ack (D140).
type WhyWaits int

const (
	// WaitsUnsaid: nothing Zunft holds says why.
	WaitsUnsaid WhyWaits = iota
	// WaitsChecksPass: the checks the fix is for were run again and don't fail any more (D127).
	WaitsChecksPass
	// WaitsBranchMoved: the branch isn't at the commit the push goes on top of any more.
	WaitsBranchMoved
	// WaitsPushesUsed: Zunft made its MaxAutoPushes pushes without an ack on the pull request.
	WaitsPushesUsed
	// WaitsOthersCommits: the branch carries someone else's commit, which a rebase replaces.
	WaitsOthersCommits
)

// PullPush is the push of a fix for a pull request's failing checks, or of a rebase of its
// branch, as the comment Zunft keeps on the pull request tells it (D140, D141).
type PullPush struct {
	Item uuid.UUID
	Pull uuid.UUID
	// Rebase: it replaces the branch with its commits on the current default branch. Else it is
	// a fix for the failing Checks.
	Rebase bool
	Checks []string
	// Onto is the pull request's commit it goes on top of or replaces; Head is its own.
	Onto, Head string
	Summary    string
	// By is the engineer who acked it; empty for a push Zunft made on its own.
	By string
	// Moved: someone else pushed to its branch, so it wasn't pushed or was taken back.
	Moved bool
	// Because is why it waits for an ack, while it does.
	Because WhyWaits
	// Link opens the task in Zunft; empty where Zunft doesn't know its own address.
	Link string
}

// TellPulls has a pull request told what becomes of each push of a fix or a rebase onto it:
// tell updates the comment Zunft keeps on it, where the outbox adds no comment of its own.
func (s *Service) TellPulls(tell func(ctx context.Context, p PullPush, news PushNews)) { s.tell = tell }

// told tells an item's pull request the news, if the item is the push of a fix or a rebase.
func (s *Service) told(ctx context.Context, item uuid.UUID, news PushNews) {
	if s.tell == nil {
		return
	}
	o, err := s.q.GetOutboxItem(ctx, item)
	if err != nil {
		s.log.Warn("outbox: telling a pull request of a push", "item", item, "err", err)
		return
	}
	p, err := s.pullPush(ctx, o)
	if err != nil {
		s.log.Warn("outbox: telling a pull request of a push", "item", item, "err", err)
		return
	}
	if p != nil {
		s.tell(ctx, *p, news)
	}
}

// WaitingPush is the push of a fix or a rebase that waits for an ack on a task, if one does.
func (s *Service) WaitingPush(ctx context.Context, workItemID uuid.UUID) (*PullPush, error) {
	o, err := s.q.WaitingPushOfWorkItem(ctx, &workItemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.pullPush(ctx, o)
}

// pullPush describes an item for its pull request's comment. nil when the item isn't the push
// of a fix for failing checks or of a rebase. Why a waiting one waits is said as things stand
// now, by what Zunft holds: the rule that lets one go asks GitHub too (autoAck).
func (s *Service) pullPush(ctx context.Context, o dbq.OutboxItem) (*PullPush, error) {
	if o.Kind != enum.OutboxPushChangeSet || o.RunID == nil || o.ChangeSetID == nil || o.WorkItemID == nil {
		return nil, nil
	}
	check, err := s.engineer.ChecksFixed(ctx, *o.RunID)
	if err != nil {
		return nil, err
	}
	conflict, err := s.engineer.Rebased(ctx, *o.RunID)
	if err != nil {
		return nil, err
	}
	p := PullPush{Item: o.ID}
	switch {
	case check != nil:
		p.Pull, p.Onto = check.PullRequestID, check.HeadSha
		var failures []struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(check.Failures, &failures)
		for _, f := range failures {
			p.Checks = append(p.Checks, f.Name)
		}
	case conflict != nil:
		p.Pull, p.Onto, p.Rebase = conflict.PullRequestID, conflict.HeadSha, true
	default:
		return nil, nil
	}
	cs, err := s.q.GetChangeSet(ctx, *o.ChangeSetID)
	if err != nil {
		return nil, err
	}
	p.Head, p.Summary, p.Moved = cs.HeadSha, cs.Summary, o.MovedTo != ""
	if !o.AutoAcked && o.DecidedBy != nil {
		if u, err := s.q.GetUser(ctx, *o.DecidedBy); err == nil {
			p.By = u.DisplayName
		}
	}
	if s.baseURL != "" {
		p.Link = fmt.Sprintf("%s/work/tasks/%s", s.baseURL, *o.WorkItemID)
	}
	if o.Status != enum.OutboxPending {
		return &p, nil
	}
	pr, err := s.q.GetPullRequest(ctx, p.Pull)
	if err != nil {
		return nil, err
	}
	switch {
	case check != nil && check.Status != enum.CheckFailed:
		p.Because = WaitsChecksPass
	case pr.HeadSha != p.Onto:
		p.Because = WaitsBranchMoved
	case pr.AutoPushes >= MaxAutoPushes:
		p.Because = WaitsPushesUsed
	case p.Rebase:
		if own, err := s.engineer.OnlyZunftPushed(ctx, *o.WorkItemID, p.Onto); err != nil {
			return nil, err
		} else if !own {
			p.Because = WaitsOthersCommits
		}
	}
	return &p, nil
}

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

// Pending lists every item that waits for a decision, oldest first: the cases show each as a
// decision of its task or review, so none may be left out.
func (s *Service) Pending(ctx context.Context) ([]Item, error) {
	rows, err := s.q.PendingOutboxItems(ctx)
	out := make([]Item, len(rows))
	for i, o := range rows {
		out[i] = s.itemFrom(ctx, o)
	}
	return out, err
}

// Push is what the item says about where its change stands (pipeline.Task): nil for no item.
func (it *Item) Push() *pipeline.Push {
	if it == nil {
		return nil
	}
	return &pipeline.Push{Status: it.Status, Fix: it.ChecksFix != nil, OpenPull: it.OpenPullURL != "", Moved: it.movedTo != ""}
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
		o, err := q.DecideOutboxItem(ctx, dbq.DecideOutboxItemParams{ID: id, Status: enum.OutboxAcked, DecidedBy: &by.ID})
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

// Reject declines an item, with a short reason that feeds back into tuning the agents. With
// sendBack, the push of a task's change goes back to the Engineer with the reason: a new run
// goes on from the change's commits and does what the reason asks (D136). Without, the change
// ends there.
func (s *Service) Reject(ctx context.Context, by core.User, id uuid.UUID, reason string, sendBack bool) (Item, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 1000 {
		return Item{}, core.Invalid("A reason of 1 to 1000 characters is required.")
	}
	var out Item
	var taken []uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if sendBack {
			// The case's lock before the item is touched: what proposes a case's pushes takes
			// them in that order too.
			o, err := q.GetOutboxItem(ctx, id)
			if err != nil {
				return core.NotFound(err)
			}
			if o.Kind != enum.OutboxPushChangeSet || o.WorkItemID == nil {
				return core.Invalid("Only the push of a task's change can be sent back to the Engineer.")
			}
			wi, err := q.GetWorkItem(ctx, *o.WorkItemID)
			if err != nil {
				return err
			}
			if _, err := q.LockCase(ctx, wi.CaseID); err != nil {
				return err
			}
		}
		o, err := q.DecideOutboxItem(ctx, dbq.DecideOutboxItemParams{ID: id, Status: enum.OutboxRejected, DecidedBy: &by.ID, Reason: reason})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("This item doesn't wait for an ack.")
		}
		if err != nil {
			return err
		}
		out = s.itemFrom(ctx, o)
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "outbox.reject", id.String(), map[string]any{"title": o.Title, "reason": reason, "sentBack": sendBack}); err != nil {
			return err
		}
		if !sendBack {
			return nil
		}
		_, taken, err = s.sendBack(ctx, tx, q, by, *o.WorkItemID, reason, &o.ID)
		return err
	})
	if err != nil {
		return out, err
	}
	// The pull request of a fix or a rebase says what became of it (D141).
	news := PushDropped
	if sendBack {
		news = PushSentBack
	}
	for _, id := range taken {
		s.told(ctx, id, PushSentBack)
	}
	s.told(ctx, id, news)
	return out, nil
}

// SendBack sends a task back to the Engineer with a person's input, wherever the task stands
// (D136): the runs at work on it are stopped, a push of its change that waits for an ack is
// taken back, and a new run goes on from the task's commits with the text (engineer.SendBack).
// On a task whose Engineer asks a question, the input is the answer.
func (s *Service) SendBack(ctx context.Context, by core.User, workItemID uuid.UUID, text string) (runs.Run, error) {
	if q, err := s.engineer.OpenQuestion(ctx, workItemID); err != nil {
		return runs.Run{}, err
	} else if q != nil {
		return s.engineer.AnswerQuestion(ctx, by, *q, text)
	}
	var next runs.Run
	var taken []uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		next, taken, err = s.sendBack(ctx, tx, s.q.WithTx(tx), by, workItemID, text, nil)
		return err
	})
	if err != nil {
		return next, err
	}
	for _, id := range taken {
		s.told(ctx, id, PushSentBack)
	}
	return next, nil
}

// sendBack does the outbox's part of sending a task back, under the case's lock, and hands the
// rest to the Engineer's service: a change that is being pushed can't be called back; the pushes
// that wait for an ack, or failed, are withdrawn; and the change that is on the server already
// is named, since the new run starts on top of it. rejected is the push the text rejects, if it
// is the reason for rejecting one. It returns the pushes it took back with the run.
func (s *Service) sendBack(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by core.User, workItemID uuid.UUID, text string, rejected *uuid.UUID) (runs.Run, []uuid.UUID, error) {
	wi, err := q.GetWorkItem(ctx, workItemID)
	if err != nil {
		return runs.Run{}, nil, core.NotFound(err)
	}
	if _, err := q.LockCase(ctx, wi.CaseID); err != nil {
		return runs.Run{}, nil, err
	}
	if c, err := q.GetCase(ctx, wi.CaseID); err != nil {
		return runs.Run{}, nil, err
	} else if c.Status == enum.CaseClosed {
		return runs.Run{}, nil, core.Invalid("The task's case is closed.")
	}
	pushes, err := q.PushesForWorkItem(ctx, &workItemID)
	if err != nil {
		return runs.Run{}, nil, err
	}
	var pushed *uuid.UUID
	for _, p := range pushes {
		switch p.Status {
		case enum.OutboxAcked, enum.OutboxRunning:
			return runs.Run{}, nil, core.Invalid("The task's change is being pushed. Give your input once it is.")
		case enum.OutboxDone:
			if pushed == nil {
				pushed = p.ChangeSetID
			}
		}
	}
	why := by.DisplayName + " sent the task back to the Engineer."
	withdrawn, err := q.WithdrawPushes(ctx, dbq.WithdrawPushesParams{WorkItemID: &workItemID, Reason: why})
	if err != nil {
		return runs.Run{}, nil, err
	}
	for _, id := range withdrawn {
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "outbox.withdraw", id.String(), map[string]any{"reason": why}); err != nil {
			return runs.Run{}, nil, err
		}
	}
	next, err := s.engineer.SendBack(ctx, tx, q, by, engineer.SendBack{WorkItem: workItemID, Text: text, Rejected: rejected, Pushed: pushed})
	return next, withdrawn, err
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
	result, openPull, err := s.perform(ctx, o)
	// A branch that someone else pushed to stays where it is: another attempt changes nothing.
	var moved *Moved
	if err != nil && !lastAttempt && !errors.As(err, &moved) {
		s.log.Warn("outbox: attempt failed, retrying", "item", id, "err", err)
		return err
	}
	status, msg, movedTo := enum.OutboxDone, "", ""
	if err != nil {
		status, msg, openPull = enum.OutboxFailed, err.Error(), ""
		if errors.As(err, &moved) {
			movedTo = moved.To
		}
	}
	bg := context.WithoutCancel(ctx)
	if _, ferr := s.q.FinishOutboxItem(bg, dbq.FinishOutboxItemParams{ID: id, Status: status, Result: result, Error: msg, OpenPullUrl: openPull, MovedTo: movedTo}); ferr != nil {
		return ferr
	}
	if werr := core.WriteAudit(bg, s.q, core.SystemActor(), "outbox."+string(status), id.String(), map[string]any{"result": result, "error": msg}); werr != nil {
		s.log.Warn("outbox: audit", "item", id, "err", werr)
	}
	// The change a person's input asked for goes onto what is on the branch now (D137): the
	// Engineer puts it there, and it comes back for an ack. The push stays failed, which it did.
	if movedTo != "" && o.ChangeSetID != nil {
		s.carryOver(bg, id, *o.ChangeSetID, movedTo)
	}
	// The push of a fix or a rebase is told in the comment Zunft keeps on the pull request, once
	// it is there or has failed, whoever acked it (D140, D141).
	if status == enum.OutboxDone {
		s.told(bg, id, PushDone)
	} else {
		s.told(bg, id, PushFailed)
	}
	return nil
}

// tells reports whether an item's push is told in the comment Zunft keeps on its pull request:
// that of a fix or a rebase, where something keeps that comment.
func (s *Service) tells(ctx context.Context, o dbq.OutboxItem) bool {
	if s.tell == nil {
		return false
	}
	p, err := s.pullPush(ctx, o)
	return err == nil && p != nil
}

// carryOver has the Engineer put a change that can't be pushed onto a branch someone else
// pushed to on top of where the branch is now, where Zunft does that on its own (D137).
func (s *Service) carryOver(ctx context.Context, item, changeSetID uuid.UUID, movedTo string) {
	run, why, err := s.engineer.CarryOver(ctx, changeSetID, movedTo)
	switch {
	case err != nil:
		s.log.Warn("outbox: carrying the change over to the branch's new head", "item", item, "err", err)
	case run != nil:
		s.log.Info("outbox: the Engineer puts the change on top of what was pushed to the branch", "item", item, "run", run.ID)
	case why != "":
		s.log.Info("outbox: the change isn't carried over to the branch's new head", "item", item, "why", why)
	}
}

// lease is the commit a push goes on top of, and only while its branch is still there: the one
// its change starts from on a pushed branch (engineer.PushedFrom), or, for a change that replaces
// the branch, the one Zunft pushed there last (pushedLast, D138). Empty for a branch Zunft
// pushes for the first time.
func (s *Service) lease(ctx context.Context, o dbq.OutboxItem, runID uuid.UUID, branch string) (lease string, replaces bool, err error) {
	if lease, err = s.engineer.PushedFrom(ctx, runID); err != nil || lease != "" {
		return lease, false, err
	}
	lease, err = s.pushedLast(ctx, o, branch)
	return lease, lease != "", err
}

// A push that waits for an ack goes onto one commit of its branch only (lease). While it waits,
// someone else may push to that branch: acking it then can only fail. Zunft doesn't leave that
// to be found at the ack (D139). Once a minute it asks each repository where the branches of its
// waiting pushes are, and takes back the push of one that moved, with where the branch is now.
// What follows is what follows a push that was refused for it (D137): the Engineer puts a
// change a person's input asked for on top of the branch's new head, and it comes back for one
// ack; any other change stays as it is, not pushed.

// TakeBackMoved takes back each push that waits for an ack and whose branch someone else pushed
// to since, and starts the Engineer where the change is put on top of their commits. It returns
// how many it took back. A repository that can't be asked is asked again at the next look.
func (s *Service) TakeBackMoved(ctx context.Context) (int, error) {
	items, err := s.q.PendingOutboxItems(ctx)
	if err != nil {
		return 0, err
	}
	type waiting struct {
		item  dbq.OutboxItem
		cs    dbq.ChangeSet
		lease string
	}
	byRepo := map[uuid.UUID][]waiting{}
	for _, o := range items {
		if o.Kind != enum.OutboxPushChangeSet || o.ChangeSetID == nil {
			continue
		}
		cs, err := s.q.GetChangeSet(ctx, *o.ChangeSetID)
		if err != nil {
			return 0, err
		}
		if cs.BundleSize == 0 || cs.Status != enum.ChangeSetReady {
			continue // nothing to push
		}
		lease, _, err := s.lease(ctx, o, cs.RunID, cs.Branch)
		if err != nil {
			return 0, err
		}
		if lease == "" {
			continue // the branch's first push
		}
		wi, err := s.q.GetWorkItem(ctx, cs.WorkItemID)
		if err != nil {
			return 0, err
		}
		byRepo[wi.RepoID] = append(byRepo[wi.RepoID], waiting{o, cs, lease})
	}
	taken := 0
	for repoID, ws := range byRepo {
		repo, err := s.runs.Repo(ctx, repoID)
		if err != nil {
			return taken, err
		}
		at := map[string]string{}
		for _, w := range ws {
			at[w.cs.Branch] = w.lease
		}
		moved, err := s.push.Moved(ctx, repo, at)
		if err != nil {
			s.log.Warn("outbox: where the branches of the waiting pushes are", "repo", repo.Name, "err", err)
			continue
		}
		for _, w := range ws {
			to := moved[w.cs.Branch]
			if to == "" {
				continue
			}
			// At a commit of the task's own, the branch was pushed by Zunft: an earlier change
			// of the task whose push was carried out while this look was under way, or reached
			// the repository and failed after. That is nobody else's commit.
			if own, err := s.q.IsChangeOfWorkItem(ctx, dbq.IsChangeOfWorkItemParams{WorkItemID: w.cs.WorkItemID, HeadSha: to}); err != nil {
				return taken, err
			} else if own {
				continue
			}
			reason := fmt.Sprintf("Someone else pushed to %s after %s.", w.cs.Branch, short(w.lease))
			o, err := s.q.WithdrawMovedPush(ctx, dbq.WithdrawMovedPushParams{ID: w.item.ID, Reason: reason, MovedTo: to})
			if errors.Is(err, pgx.ErrNoRows) {
				continue // acked or rejected meanwhile: the push itself finds the branch moved
			}
			if err != nil {
				return taken, err
			}
			taken++
			if err := core.WriteAudit(ctx, s.q, core.SystemActor(), "outbox.withdraw", o.ID.String(), map[string]any{"reason": reason, "from": w.lease, "movedTo": to}); err != nil {
				s.log.Warn("outbox: audit", "item", o.ID, "err", err)
			}
			s.told(ctx, o.ID, PushTakenBack)
			s.carryOver(ctx, o.ID, w.cs.ID, to)
		}
	}
	return taken, nil
}

// pushedLast is the commit Zunft pushed last to a task's branch: the head of the change of the
// task's newest push that was carried out, other than this one. Empty when it pushed none there.
func (s *Service) pushedLast(ctx context.Context, o dbq.OutboxItem, branch string) (string, error) {
	if o.WorkItemID == nil {
		return "", nil
	}
	pushes, err := s.q.PushesForWorkItem(ctx, o.WorkItemID)
	if err != nil {
		return "", err
	}
	for _, p := range pushes {
		if p.ID == o.ID || p.Status != enum.OutboxDone || p.ChangeSetID == nil {
			continue
		}
		cs, err := s.q.GetChangeSet(ctx, *p.ChangeSetID)
		if err != nil {
			return "", err
		}
		// A change without commits pushed nothing; a task that was renamed has another branch.
		if cs.BundleSize > 0 && cs.Branch == branch {
			return cs.HeadSha, nil
		}
	}
	return "", nil
}

// perform carries an item out and says what it did; openPull is where a person opens the pull
// request for a change it pushed, if that is theirs to do (D124).
func (s *Service) perform(ctx context.Context, o dbq.OutboxItem) (result, openPull string, err error) {
	switch o.Kind {
	case enum.OutboxPushChangeSet:
		if o.ChangeSetID == nil {
			return "", "", errors.New("the item has no change set")
		}
		tc, err := s.engineer.ChangeSetToCheck(ctx, *o.ChangeSetID)
		if err != nil {
			return "", "", err
		}
		if tc.ChangeSet.Status != enum.ChangeSetReady {
			return "", "", fmt.Errorf("the change set is %s, not ready", tc.ChangeSet.Status)
		}
		// A follow-up fix for failing checks goes on top of the commit that failed, and only
		// while the branch is still there (D97, D98); a rebase of a branch that couldn't merge,
		// only while it is still at the head that conflicted (D133); a change a person's input
		// asked for on a pushed branch, only onto the head it started from (D136). The same
		// holds for a change that revises one of those.
		// Any other change doesn't start on the branch: it is the task done again from its base,
		// and replaces what Zunft pushed for it before. Only that: where someone else pushed to
		// the branch since, it stays as it is (D138).
		lease, replaces, err := s.lease(ctx, o, tc.ChangeSet.RunID, tc.ChangeSet.Branch)
		if err != nil {
			return "", "", err
		}
		if len(tc.Bundle) == 0 {
			return "", "", nil
		}
		// A retry pushes the same commits again.
		result, err := s.push.Push(ctx, tc.Repo, tc.ChangeSet, tc.Bundle, lease)
		// The branch is gone: nobody's commits are there to push over, and the change that
		// replaces it makes it anew.
		var moved *Moved
		if replaces && errors.As(err, &moved) && moved.To == "" {
			result, err = s.push.Push(ctx, tc.Repo, tc.ChangeSet, tc.Bundle, "")
		}
		if err != nil {
			return result, "", err
		}
		pr, openPull, err := s.pullFor(ctx, o, tc)
		if err != nil {
			return "", "", fmt.Errorf("pushed to %s, but the pull request: %w", tc.Repo.Name, err)
		}
		if pr != "" {
			result += " " + pr
		}
		return result, openPull, nil
	case enum.OutboxPostReview:
		result, err := s.postReview(ctx, o)
		return result, "", err
	}
	return "", "", fmt.Errorf("unknown kind %q", o.Kind)
}

var commitLike = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// pullFor sees to the pull request for a pushed change in a repository the GitHub App covers;
// nothing for others. It says what it did, and where a person opens the pull request if that is
// left to them.
func (s *Service) pullFor(ctx context.Context, o dbq.OutboxItem, tc engineer.ToCheck) (result, openPull string, err error) {
	if s.github == nil {
		return "", "", nil
	}
	r, ok := s.github.Covers(tc.Repo.Remote)
	if !ok {
		return "", "", nil
	}
	result, openPull, err = s.openPull(ctx, o, tc, r)
	if errors.Is(err, githubapp.ErrNotInstalled) {
		return "", "", nil
	}
	return result, openPull, err
}

// openPull sees to the pull request for a pushed change set. The open one from its branch is
// told what changed. Where there is none, a person opens it, from GitHub's form filled in with
// the task and what the Engineer did: its address is returned, and the task waits for them
// (D124). With appOpens, the App opens a draft itself, naming the engineer who acked it (D34).
func (s *Service) openPull(ctx context.Context, o dbq.OutboxItem, tc engineer.ToCheck, r githubapp.Repo) (result, openPull string, err error) {
	it := s.itemFrom(ctx, o)
	wi, err := s.engineer.WorkItem(ctx, tc.ChangeSet.WorkItemID)
	if err != nil {
		return "", "", err
	}
	others, err := s.caseRepos(ctx, wi)
	if err != nil {
		return "", "", err
	}
	base := wi.Base
	if commitLike.MatchString(base) {
		base = tc.Repo.DefaultBranch
	}
	cs := tc.ChangeSet
	// The repository's pull request template, once for both paths; a fetch error is logged and
	// treated as no template. It fills the form for the changes whose Engineer drafted none.
	template, err := s.github.PullTemplate(ctx, r)
	if err != nil {
		s.log.Warn("outbox: the repository's pull request template", "repo", r.String(), "err", err)
	}
	title := prTitle(wi, cs)
	var pr githubapp.PullRequest
	created := false
	if s.appOpens {
		if pr, created, err = s.github.OpenDraft(ctx, r, cs.Branch, base, title, s.pullBody(wi, cs, it.DecidedBy, template, others, 6000, 4000)); err != nil {
			return "", "", err
		}
	} else {
		open, err := s.github.OpenFrom(ctx, r, cs.Branch)
		if err != nil {
			return "", "", err
		}
		if open == nil {
			return "It waits for a person to open the pull request.", s.pullForm(r, wi, cs, base, title, it.DecidedBy, template, others), nil
		}
		pr = *open
	}
	// A new version of the change that an engineer acked is told in a comment of its own. A fix
	// for failing checks and a rebase are told in the comment Zunft keeps on the pull request,
	// which is edited in place once the push is recorded, whoever acked it (Execute; D140, D141).
	if !created && !it.WithoutAck && !s.tells(ctx, o) {
		msg := gfm.Title("🚀", "New version of this change") +
			fmt.Sprintf("Zunft pushed a new version of this change (%s); %s approved it in Zunft.", short(cs.HeadSHA), it.DecidedBy)
		if it.ChecksFix != nil {
			msg = gfm.Title("🚀", "Zunft pushed a fix") + fmt.Sprintf("Zunft pushed a fix for the failing checks %s (%s); %s approved it in Zunft.",
				strings.Join(it.ChecksFix.Checks, ", "), short(cs.HeadSHA), it.DecidedBy)
		}
		if cs.Summary != "" {
			msg += gfm.Fold("What the Engineer changed", quote(cs.Summary))
		}
		if _, err := s.github.Comment(ctx, r, pr.Number, msg); err != nil {
			return "", "", err
		}
	}
	state := enum.PullOpen
	if pr.State != "open" {
		state = map[bool]enum.PullState{true: enum.PullMerged, false: enum.PullClosed}[pr.Merged]
	}
	if _, err := s.q.UpsertPullRequest(ctx, dbq.UpsertPullRequestParams{
		RepoID: tc.Repo.ID, Number: int32(pr.Number), Url: pr.URL, Title: pr.Title, HeadBranch: pr.Head, BaseBranch: pr.Base,
		HeadSha: cs.HeadSHA, State: state, Draft: pr.Draft, Author: pr.Author, WorkItemID: &wi.ID,
	}); err != nil {
		return "", "", err
	}
	if created {
		return fmt.Sprintf("Opened draft pull request #%d: %s", pr.Number, pr.URL), "", nil
	}
	return fmt.Sprintf("Updated pull request #%d: %s", pr.Number, pr.URL), "", nil
}

// pullForm is where a person opens the pull request for a pushed change set: GitHub's form with
// the title and body the change asks for, a person can still change both. An address holds less
// than a pull request's body, so the body is cut until it fits: first the repository's template,
// whole, or the Engineer's draft cut to each room; then just the template's headings with the
// minimal body; then today's no-template body; the line that says where the change comes from
// always stays.
func (s *Service) pullForm(r githubapp.Repo, wi engineer.WorkItem, cs engineer.ChangeSet, base, title, by, template string, others []string) string {
	for _, room := range [][2]int{{1500, 2000}, {600, 1000}, {200, 400}} {
		u := s.github.NewPullURL(r, cs.Branch, base, title, s.pullBody(wi, cs, by, template, others, room[0], room[1]))
		if len(u) <= githubapp.MaxPullURL {
			return u
		}
	}
	if template != "" {
		u := s.github.NewPullURL(r, cs.Branch, base, title, templateHeadings(template)+"\n\n"+s.pullBody(wi, cs, by, "", others, 0, 0))
		if len(u) <= githubapp.MaxPullURL {
			return u
		}
	}
	return s.github.NewPullURL(r, cs.Branch, base, title, s.pullBody(wi, cs, by, "", others, 0, 0))
}

// prTitle is the title of the pull request for a change: the Engineer's draft when it drafted
// one, else the task's title.
func prTitle(wi engineer.WorkItem, cs engineer.ChangeSet) string {
	if t := strings.TrimSpace(cs.PRTitle); t != "" {
		return t
	}
	return wi.Title
}

// pullBody describes Zunft's change for the people on GitHub: what the Engineer drafted (D124)
// where it drafted a title and description, else the repository's pull request template, if it
// has one, filled in; otherwise Zunft's own body. The task's description and the Engineer's
// summary get at most describe and summary bytes; with 0, they're left out.
func (s *Service) pullBody(wi engineer.WorkItem, cs engineer.ChangeSet, by, template string, others []string, describe, summary int) string {
	// The Engineer's draft, used as it is: cut to what the path holds, the attribution still ends it.
	if body := strings.TrimSpace(cs.PRBody); body != "" && describe+summary > 0 {
		return clip(body, describe+summary) + "\n\n" + attribution(wi, by, s.baseURL)
	}
	frags := bodyFragments(wi, cs, others, describe, summary)
	if template == "" {
		// Zunft's own body, byte for byte as before.
		var b strings.Builder
		part := func(body string) {
			if body != "" {
				b.WriteString(body + "\n\n")
			}
		}
		part(frags[0].body)
		part(frags[1].body)
		if did := frags[2].body; did != "" {
			b.WriteString("### What Zunft's Engineer did\n\n" + did + "\n\n")
		}
		part(frags[3].body)
		b.WriteString(attribution(wi, by, s.baseURL))
		return b.String()
	}
	return arrangeBody(template, frags, attribution(wi, by, s.baseURL), cs)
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

// caseRepos names the other repositories that have tasks in a task's case: what a plan that
// spans repositories changes besides this one (D112).
func (s *Service) caseRepos(ctx context.Context, wi engineer.WorkItem) ([]string, error) {
	items, err := s.q.WorkItemsForCase(ctx, wi.CaseID)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, it := range items {
		if it.RepoID == wi.Repo.ID {
			continue
		}
		r, err := s.runs.Repo(ctx, it.RepoID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(names, r.Name) {
			names = append(names, r.Name)
		}
	}
	return names, nil
}
