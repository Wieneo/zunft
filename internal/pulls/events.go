package pulls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/githubapp"
	"zunft/internal/outbox"
	"zunft/internal/qa"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// Service handles the events the receiver stored, in the worker.
type Service struct {
	pool     *pgxpool.Pool
	q        *dbq.Queries
	runs     *runs.Service
	engineer *engineer.Service
	qa       *qa.Service
	log      *slog.Logger
	// cache is the worker's clone of each repository, nil without one: the conflicts sweep
	// merges the open pull requests against it (D133).
	cache *repocache.Cache
	// app reads checks and logs; checks looks at them soon; outbox pushes fixes a person's
	// approval covers. All nil without the App.
	app    *githubapp.App
	checks ChecksQueue
	outbox *outbox.Service
}

func New(pool *pgxpool.Pool, ag agents.Set, log *slog.Logger) *Service {
	return &Service{pool: pool, q: dbq.New(pool), runs: ag.Runs, engineer: ag.Engineer, qa: ag.QA, log: log}
}

// WithCache lets the conflicts sweep merge against the worker's repo cache (D133).
func (s *Service) WithCache(c *repocache.Cache) *Service {
	s.cache = c
	return s
}

// WithGitHub has the service read checks with the App, looking at them through queue, and tell
// the outbox about approvals.
func (s *Service) WithGitHub(app *githubapp.App, queue ChecksQueue, ob *outbox.Service) *Service {
	s.app, s.checks, s.outbox = app, queue, ob
	return s
}

// Handle handles a stored event once; an error asks for another attempt.
func (s *Service) Handle(ctx context.Context, id int64) error {
	ev, err := s.q.GetGitHubEvent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && ev.HandledAt != nil {
		return nil // pruned, or handled already
	}
	if err != nil {
		return err
	}
	note, err := s.handle(ctx, ev)
	if err != nil {
		return err
	}
	s.log.Info("github: event", "event", ev.Event, "action", ev.Action, "delivery", ev.Delivery, "note", note)
	return s.q.FinishGitHubEvent(ctx, dbq.FinishGitHubEventParams{ID: id, Note: note})
}

func (s *Service) handle(ctx context.Context, ev dbq.GithubEvent) (string, error) {
	switch ev.Event {
	case "pull_request":
		var e github.PullRequestEvent
		if err := json.Unmarshal(ev.Payload, &e); err != nil {
			return "not a pull request event: " + err.Error(), nil
		}
		return s.pullRequest(ctx, &e)
	case "pull_request_review":
		var e github.PullRequestReviewEvent
		if err := json.Unmarshal(ev.Payload, &e); err != nil {
			return "not a review event: " + err.Error(), nil
		}
		return s.review(ctx, &e)
	case "check_run":
		var e github.CheckRunEvent
		if err := json.Unmarshal(ev.Payload, &e); err != nil {
			return "not a check run event: " + err.Error(), nil
		}
		if e.GetAction() != "completed" {
			return "check run " + e.GetAction(), nil
		}
		return s.checksDone(ctx, e.GetRepo(), e.GetCheckRun().GetHeadSHA())
	case "check_suite":
		var e github.CheckSuiteEvent
		if err := json.Unmarshal(ev.Payload, &e); err != nil {
			return "not a check suite event: " + err.Error(), nil
		}
		if e.GetAction() != "completed" {
			return "check suite " + e.GetAction(), nil
		}
		return s.checksDone(ctx, e.GetRepo(), e.GetCheckSuite().GetHeadSHA())
	case "status":
		// A commit status, which CI systems outside GitHub report instead of a check run (D126).
		var e github.StatusEvent
		if err := json.Unmarshal(ev.Payload, &e); err != nil {
			return "not a status event: " + err.Error(), nil
		}
		if e.GetState() == "pending" {
			return "status " + e.GetContext() + " pending", nil
		}
		return s.checksDone(ctx, e.GetRepo(), e.GetSHA())
	}
	return "not handled yet", nil
}

// repoFor is the repository in Zunft an event is about, by its clone URL or its page.
func (s *Service) repoFor(ctx context.Context, r *github.Repository) (dbq.Repo, error) {
	var remotes []string
	for _, u := range []string{r.GetCloneURL(), r.GetHTMLURL()} {
		if u != "" {
			u = strings.TrimSuffix(u, ".git")
			remotes = append(remotes, u, u+".git")
		}
	}
	return s.q.RepoByRemote(ctx, remotes)
}

// pullRequest keeps Zunft's record of a pull request, and has QA review a person's pull request
// when it's opened, reopened or marked ready for review: drafts wait until they're ready, and
// new pushes are reviewed again when someone asks in Zunft (decided 2026-12-11). A pull request
// that carries a task's change as QA reviewed it before the ack isn't reviewed a second time,
// whoever opened it (D124).
func (s *Service) pullRequest(ctx context.Context, e *github.PullRequestEvent) (string, error) {
	repo, err := s.repoFor(ctx, e.GetRepo())
	if errors.Is(err, pgx.ErrNoRows) {
		return "not a repository in Zunft", nil
	}
	if err != nil {
		return "", err
	}
	p := e.GetPullRequest()
	row, err := s.record(ctx, repo.ID, p)
	if err != nil {
		return "", err
	}
	// A pull request that ended — merged, or closed without merging — retires the pending posts
	// of its review: nothing is left to post them on (D131).
	if row.State != enum.PullOpen && row.ReviewRequestID != nil && s.outbox != nil {
		ended := "closed without merging"
		if row.State == enum.PullMerged {
			ended = "merged"
		}
		reason := fmt.Sprintf("pull request #%d %s", row.Number, ended)
		if err := s.outbox.WithdrawReviewPosts(ctx, *row.ReviewRequestID, reason); err != nil {
			return "", err
		}
	}
	action := e.GetAction()
	switch {
	case action != "opened" && action != "reopened" && action != "ready_for_review":
		return fmt.Sprintf("#%d %s", row.Number, action), nil
	case row.State != enum.PullOpen:
		return fmt.Sprintf("#%d is %s", row.Number, row.State), nil
	}
	if row.WorkItemID != nil {
		own, err := s.q.OwnPushedBranch(ctx, dbq.OwnPushedBranchParams{RepoID: repo.ID, Branch: row.HeadBranch})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err == nil && own.Reviewed && own.HeadSha == row.HeadSha {
			return fmt.Sprintf("#%d %s: it carries a task's change, which QA reviewed before the ack", row.Number, action), nil
		}
	}
	switch {
	case row.Draft:
		return fmt.Sprintf("#%d is a draft: QA reviews it once it's ready", row.Number), nil
	case !s.runs.RoleOn(runs.RoleQA):
		return "QA is switched off", nil
	}
	_, err = s.qa.ReviewPull(ctx, row.ID, qa.ReviewRequestInput{
		Title: p.GetTitle(), Description: p.GetBody(), Base: p.GetBase().GetRef(), Head: p.GetHead().GetSHA(),
	})
	var invalid *core.ValidationError
	if errors.As(err, &invalid) {
		return fmt.Sprintf("#%d not reviewed: %s", row.Number, invalid.Msg), nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("#%d %s: QA reviews it", row.Number, action), nil
}

// review keeps track of people's approvals: one that stands lets Zunft push follow-up fixes for
// failing checks without an ack (D98), and a fix waiting in the Inbox goes right away.
func (s *Service) review(ctx context.Context, e *github.PullRequestReviewEvent) (string, error) {
	repo, err := s.repoFor(ctx, e.GetRepo())
	if errors.Is(err, pgx.ErrNoRows) {
		return "not a repository in Zunft", nil
	}
	if err != nil {
		return "", err
	}
	row, err := s.record(ctx, repo.ID, e.GetPullRequest())
	if err != nil {
		return "", err
	}
	user := e.GetReview().GetUser()
	login, state := user.GetLogin(), strings.ToLower(e.GetReview().GetState())
	if user.GetType() == "Bot" || strings.HasSuffix(login, "[bot]") {
		return fmt.Sprintf("#%d: a bot's review", row.Number), nil
	}
	approved := e.GetAction() == "submitted" && state == "approved"
	gone := e.GetAction() == "dismissed" || state == "changes_requested"
	if !approved && !gone {
		return fmt.Sprintf("#%d: review %s", row.Number, e.GetAction()), nil
	}
	by := ""
	if approved {
		by = login
	}
	if err := s.q.SetPullRequestApproval(ctx, dbq.SetPullRequestApprovalParams{RepoID: repo.ID, Number: row.Number, ApprovedBy: by, Login: login}); err != nil {
		return "", err
	}
	if !approved {
		return fmt.Sprintf("#%d: %s's approval went", row.Number, login), nil
	}
	if s.outbox != nil && row.WorkItemID != nil {
		it, err := s.outbox.Approved(ctx, row.ID)
		if err != nil {
			return "", err
		}
		if it != nil {
			return fmt.Sprintf("#%d approved by %s: the waiting fix goes without an ack", row.Number, login), nil
		}
	}
	return fmt.Sprintf("#%d approved by %s", row.Number, login), nil
}

// record stores a pull request as GitHub describes it. One from a branch Zunft pushed for a task
// carries that task's change, whoever opened it: where a person opens the pull requests (D124),
// this is how the task gets its own. Only a branch of the repository itself counts: a fork can
// have a branch of any name.
func (s *Service) record(ctx context.Context, repoID uuid.UUID, p *github.PullRequest) (dbq.PullRequest, error) {
	state := enum.PullOpen
	if p.GetState() == "closed" {
		state = enum.PullClosed
		if p.GetMerged() {
			state = enum.PullMerged
		}
	}
	var task *uuid.UUID
	if head, base := p.GetHead().GetRepo(), p.GetBase().GetRepo(); head != nil && base != nil && head.GetID() == base.GetID() {
		own, err := s.q.OwnPushedBranch(ctx, dbq.OwnPushedBranchParams{RepoID: repoID, Branch: p.GetHead().GetRef()})
		switch {
		case err == nil:
			task = &own.WorkItemID
		case !errors.Is(err, pgx.ErrNoRows):
			return dbq.PullRequest{}, err
		}
	}
	return s.q.UpsertPullRequest(ctx, dbq.UpsertPullRequestParams{
		RepoID: repoID, Number: int32(p.GetNumber()), Url: p.GetHTMLURL(), Title: p.GetTitle(),
		HeadBranch: p.GetHead().GetRef(), BaseBranch: p.GetBase().GetRef(), HeadSha: p.GetHead().GetSHA(),
		State: state, Draft: p.GetDraft(), Author: p.GetUser().GetLogin(), WorkItemID: task,
	})
}

// Prune deletes events older than 30 days.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	return s.q.DeleteOldGitHubEvents(ctx)
}
