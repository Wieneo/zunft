// Package engineer is the Engineer's work: tickets and the runs on them, the change sets those
// runs upload and what the checks say about them, questions and answers (D100), fixes of findings
// (D95) and of failed CI checks, and QA's review of a change before the ack (D102). A ticket
// changes one repository; what another one needs goes back to the Architect (D112).
package engineer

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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/dependencies"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// Tickets (work items): what the Engineer implements

// Queue starts the worker's checks of an uploaded change set, in the transaction that stores it.
type Queue interface {
	EnqueueChangeSetCheck(ctx context.Context, tx pgx.Tx, changeSetID uuid.UUID) error
}

type Service struct {
	pool  *pgxpool.Pool
	q     *dbq.Queries
	runs  *runs.Service
	deps  *dependencies.Service
	cfg   Config
	queue Queue
	log   *slog.Logger
	// plan gives what a ticket needs in another repository to the Architect (PlanWith); nil: it
	// stays a note for people.
	plan func(ctx context.Context, tx pgx.Tx, q *dbq.Queries, f FollowUp) (Planned, error)
	// pullTemplates fetches a repository's pull request template for the runs to draft the change's
	// pull request from (WithPullTemplates); nil: no template.
	pullTemplates func(ctx context.Context, repo runs.Repo) (string, error)
}

// Planned is what became of a need in another repository.
type Planned int

const (
	// Left: nobody plans it. It stays with the people who review the change.
	Left Planned = iota
	// Covered: the case has work in that repository already, which is most likely what the
	// ticket means. Planning it again would do it twice.
	Covered
	// Taken: the Architect plans it, as a follow-up in the case.
	Taken
)

// FollowUp is a change another repository needs so that a ticket's change works: said by the
// Engineer when it submits (ResultInput.Elsewhere), or seen by Zunft when a run changed a
// repository that isn't its ticket's.
type FollowUp struct {
	// Ticket is the ticket it came up in.
	Ticket dbq.WorkItem
	// Repo is the other repository, by name, as the Engineer wrote it.
	Repo string
	// Change is what must change there.
	Change string
}

// PlanWith sets who plans what a ticket needs in another repository: the Architect's package,
// which builds on this one. f says what became of the need.
func (s *Service) PlanWith(f func(ctx context.Context, tx pgx.Tx, q *dbq.Queries, f FollowUp) (Planned, error)) {
	s.plan = f
}

// WithPullTemplates sets how an Engineer run gets its repository's pull request template, for
// the change it proposes to draft its pull request's title and description from (D124). A run
// whose repository has none proposes without one.
func (s *Service) WithPullTemplates(f func(ctx context.Context, repo runs.Repo) (string, error)) {
	s.pullTemplates = f
}

// followUp hands a need in another repository to the Architect, in the caller's transaction, and
// says what became of it.
func (s *Service) followUp(ctx context.Context, tx pgx.Tx, q *dbq.Queries, f FollowUp) (Planned, error) {
	if s.plan == nil {
		return Left, nil
	}
	return s.plan(ctx, tx, q, f)
}

// Config is the Engineer's settings.
type Config struct {
	// Timeout is a run's working time.
	Timeout time.Duration
	// QABeforeAck: QA reviews each checked change set before it waits for the ack (D102).
	QABeforeAck bool
	// ReviewTimeout is the working time of QA's run on such a change. That kind of run is this
	// package's, which knows change sets; the time is QA's.
	ReviewTimeout time.Duration
	// MaxChangeSetBytes is the largest git bundle a run may upload.
	MaxChangeSetBytes int64
}

// New makes the service and registers the kinds of run on tickets and change sets: the
// Engineer's, and QA's review of a change. It continues a paused ticket when the decisions on
// its run's dependency requests are in.
func New(pool *pgxpool.Pool, rs *runs.Service, cfg Config, deps *dependencies.Service, queue Queue, log *slog.Logger) *Service {
	s := &Service{pool: pool, q: dbq.New(pool), runs: rs, deps: deps, cfg: cfg, queue: queue, log: log}
	rs.Handle(runs.KindTicket, runs.Work{Change: s.ticketChange, Brief: s.briefTicket, Again: s.engineerAgain, Uploads: s.ticketUploads, Time: cfg.Timeout})
	rs.Handle(runs.KindChangeReview, runs.Work{Change: s.changeReviewChange, Brief: s.briefChangeReview, Time: cfg.ReviewTimeout})
	deps.WhenSettled(s.ContinueAfterDependencies)
	return s
}

type WorkItem struct {
	ID uuid.UUID `json:"id"`
	// CaseID is the case the ticket belongs to (D101).
	CaseID      uuid.UUID  `json:"caseId"`
	Repo        runs.Repo  `json:"repo"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Base        string     `json:"base" doc:"Branch the change starts from"`
	CreatedAt   time.Time  `json:"createdAt"`
	FindingID   *uuid.UUID `json:"findingId,omitempty" doc:"The finding it's made from, if any"`
	Automatic   bool       `json:"automatic" doc:"Zunft made it from a finding on its own, when the model had room (D95)"`
	// The latest run and its change set, if any.
	LatestRun *runs.Run  `json:"latestRun"`
	ChangeSet *ChangeSet `json:"changeSet"`
	// The pull request the outbox opened for it on GitHub, if any (step 5b).
	PullRequest *runs.PullRequest `json:"pullRequest"`
	// PullRequests are all of the ticket's pull requests: its repository's, and for a ticket from
	// before a task changed one repository only (D112), those in other repositories too.
	PullRequests []runs.PullRequest `json:"pullRequests"`
	// Inputs are what people asked for on the task after it started, oldest first (D136).
	Inputs []Input `json:"inputs"`
}

type WorkItemInput struct {
	RepoID      uuid.UUID
	Title       string
	Description string
	Base        string
	// Start the Engineer right away.
	Start bool
	// Finding is the finding the task is made from, if any: a new one is acknowledged with it.
	Finding *uuid.UUID
	// Case is the open case the ticket joins; none: the ticket opens a case of its own (D101).
	Case *uuid.UUID
}

func (s *Service) CreateWorkItem(ctx context.Context, by core.User, in WorkItemInput) (WorkItem, error) {
	in.Title, in.Description, in.Base = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description), strings.TrimSpace(in.Base)
	repo, err := s.runs.Repo(ctx, in.RepoID)
	if err != nil {
		return WorkItem{}, err
	}
	if in.Base == "" {
		in.Base = repo.DefaultBranch
	}
	switch {
	case in.Title == "" || len(in.Title) > 200:
		return WorkItem{}, core.Invalid("Title must be 1 to 200 characters.")
	case len(in.Description) > 20000:
		return WorkItem{}, core.Invalid("Description must be at most 20,000 characters.")
	case !runs.ValidRef(in.Base):
		return WorkItem{}, core.Invalid("Base must be a branch, tag or commit.")
	}
	var id uuid.UUID
	err = dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		caseID, err := s.CaseFor(ctx, q, by, in)
		if err != nil {
			return err
		}
		wi, err := q.InsertWorkItem(ctx, dbq.InsertWorkItemParams{
			RepoID: repo.ID, Title: in.Title, Description: in.Description, Base: in.Base, CreatedBy: &by.ID, FindingID: in.Finding, CaseID: caseID,
		})
		if err != nil {
			return err
		}
		id = wi.ID
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "work_item.create", wi.ID.String(), map[string]any{"repo": repo.Name}); err != nil {
			return err
		}
		if in.Finding != nil {
			n, err := q.AcknowledgeNewFinding(ctx, dbq.AcknowledgeNewFindingParams{ID: *in.Finding, DecidedBy: &by.ID})
			if err != nil {
				return err
			}
			if n > 0 {
				if err := core.WriteAudit(ctx, q, core.UserActor(by), "finding.acknowledged", in.Finding.String(), map[string]any{"workItem": wi.ID}); err != nil {
					return err
				}
			}
		}
		if in.Start {
			_, err = s.QueueEngineer(ctx, tx, q, &by.ID, core.UserActor(by), wi)
		}
		return err
	})
	if err != nil {
		return WorkItem{}, err
	}
	return s.WorkItem(ctx, id)
}

// WorkItemRuns lists a ticket's runs, newest first.
func (s *Service) WorkItemRuns(ctx context.Context, id uuid.UUID) ([]runs.Run, error) {
	rows, err := s.q.RunsForWorkItem(ctx, &id)
	if err != nil {
		return nil, err
	}
	// QA's runs on the ticket's change sets before the ack (D102).
	reviews, err := s.q.ReviewRunsForWorkItem(ctx, id)
	if err != nil {
		return nil, err
	}
	rows = append(rows, reviews...)
	slices.SortFunc(rows, func(a, b dbq.Run) int { return b.CreatedAt.Compare(a.CreatedAt) })
	out := make([]runs.Run, len(rows))
	for i, r := range rows {
		out[i] = runs.RunFrom(r)
	}
	return out, nil
}

// CaseFor is the case a new ticket belongs to: the open case it joins, or a new one with the
// ticket's title, made from the finding if there is one.
func (s *Service) CaseFor(ctx context.Context, q *dbq.Queries, by core.User, in WorkItemInput) (uuid.UUID, error) {
	if in.Case != nil {
		c, err := q.GetCase(ctx, *in.Case)
		if err != nil {
			return uuid.Nil, core.NotFound(err)
		}
		if c.Status == enum.CaseClosed {
			return uuid.Nil, core.Invalid("That case is closed.")
		}
		if _, err := q.ReopenCase(ctx, c.ID); err != nil {
			return uuid.Nil, err
		}
		return c.ID, nil
	}
	kind := enum.CaseKindTask
	if in.Finding != nil {
		kind = enum.CaseKindFinding
	}
	c, err := q.InsertCase(ctx, dbq.InsertCaseParams{Kind: kind, Title: in.Title, FindingID: in.Finding, CreatedBy: &by.ID})
	if err != nil {
		return uuid.Nil, err
	}
	return c.ID, core.WriteAudit(ctx, q, core.UserActor(by), "case.open", c.ID.String(), map[string]any{"kind": kind, "title": in.Title})
}

// StartEngineer starts an Engineer run on a ticket; one at a time per ticket.
func (s *Service) StartEngineer(ctx context.Context, by core.User, id uuid.UUID) (runs.Run, error) {
	var out runs.Run
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		wi, err := q.GetWorkItem(ctx, id)
		if err != nil {
			return core.NotFound(err)
		}
		prior, err := q.RunsForWorkItem(ctx, &wi.ID)
		if err != nil {
			return err
		}
		if len(prior) > 0 && (prior[0].Status == enum.RunQueued || prior[0].Status == enum.RunRunning) {
			return core.Invalid("The Engineer is working on this task already.")
		}
		if _, err := q.ReopenCase(ctx, wi.CaseID); err != nil {
			return err
		}
		// A run on a person's input that handed nothing in is tried again on that input (D136),
		// and one that was to put a change on top of what someone else pushed, on that (D137).
		if len(prior) > 0 {
			if next, ok, err := s.repeat(ctx, tx, q, &by.ID, core.UserActor(by), wi, prior[0]); err != nil || ok {
				out = next
				return err
			}
		}
		out, err = s.QueueEngineer(ctx, tx, q, &by.ID, core.UserActor(by), wi)
		return err
	})
	return out, err
}

// QueueEngineer queues an Engineer run on a ticket for a person, or for nobody (by nil) when
// Zunft fixes a finding on its own (D95); actor is who started it: the person, or Zunft when it
// fixes a finding or tries a failed run again.
func (s *Service) QueueEngineer(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, wi dbq.WorkItem) (runs.Run, error) {
	return s.queueEngineer(ctx, tx, q, by, actor, wi, enum.RunStart, nil)
}

// StartReadyDependents starts the Engineers on the plan's tickets whose dependency's change is
// checked by now (D144): a design's dependent ticket waits for the change it builds on, and
// begins once that change is ready or under review, so it can build against the new code. The
// change set's check starts it at once; the worker sweeps for it too, so one that became ready
// another way is picked up. A ticket that already ran (or is running) is left alone: its retry
// is the retry sweep's, and its failure isn't started blindly again. Returns how many it started.
func (s *Service) StartReadyDependents(ctx context.Context) (int, error) {
	ids, err := s.q.DependentsToStart(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
			// Between the query and here another worker may have started the ticket.
			latest, err := q.LatestRunForWorkItem(ctx, &id)
			if err == nil {
				if latest.Status == enum.RunQueued || latest.Status == enum.RunRunning {
					return nil
				}
				return nil // it has ran once; its retry is the retry sweep's (D144)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			wi, err := q.GetWorkItem(ctx, id)
			if err != nil {
				return err
			}
			if wi.DependsOn == nil {
				return nil
			}
			run, err := s.QueueEngineer(ctx, tx, q, nil, core.SystemActor(), wi)
			if err != nil {
				return err
			}
			// The ticket this one builds on is read at its change's head (D144): the run sees the
			// new code it is written against. Even when the map doesn't link the two repositories.
			dep, err := q.GetWorkItem(ctx, *wi.DependsOn)
			if err != nil {
				return err
			}
			if dep.RepoID != wi.RepoID {
				if err := s.runs.AddRead(ctx, tx, q, run.ID, dep.RepoID, "a task this one builds on"); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// queueEngineer queues an Engineer run on a ticket for a reason: the ticket from the start, or
// one of the things a later run on it does (enum.RunReason). continues is the run whose commits
// it goes on from, for a reason that continues one. The reason is the run's from here on: its
// starting commit and its briefing follow from it.
func (s *Service) queueEngineer(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, wi dbq.WorkItem, reason enum.RunReason, continues *uuid.UUID) (runs.Run, error) {
	if !s.runs.RoleOn(runs.RoleEngineer) {
		return runs.Run{}, s.runs.OffErr(runs.RoleEngineer)
	}
	// A run on a person's input goes on from a run's commits when they aren't pushed (D136).
	if reason != enum.RunInput && reason.Continues() != (continues != nil) {
		return runs.Run{}, fmt.Errorf("an Engineer run for %q: continues a run = %v", reason, continues != nil)
	}
	r, err := s.runs.Queue(ctx, tx, q, runs.NewRun{Kind: runs.KindTicket, Repo: wi.RepoID, By: by, WorkItem: &wi.ID, Reason: reason, Continues: continues})
	if err != nil {
		return runs.Run{}, err
	}
	return r, core.WriteAudit(ctx, q, actor, "run.start", r.ID.String(), map[string]any{"role": runs.RoleEngineer, "workItem": wi.ID.String(), "reason": reason})
}

// ticketChange is the commit an Engineer run starts from: its ticket's base; for a follow-up fix
// of failed checks, the commit that failed (step 5b); for a conflict fix, the default branch's
// head the branch was merged against and the branch's own head to rebase (D133); for a run that
// continues a paused task, where the paused change started (D99); for a run on a person's input,
// the head of the pushed branch, or where the change it goes on from started (D136); for a run
// that puts a change on top of what someone else pushed, the branch's new head (D137).
func (s *Service) ticketChange(ctx context.Context, run runs.Run, _ runs.Repo) (string, string, error) {
	switch {
	case run.Reason == enum.RunMoved:
		head, err := s.movedTo(ctx, run.ID, run.ContinuesRunID)
		return head, head, err
	case run.Reason == enum.RunConflict:
		c, err := s.q.ConflictForRun(ctx, &run.ID)
		return c.BaseSha, c.HeadSha, err
	case run.Reason == enum.RunChecks:
		c, err := s.q.CheckForRun(ctx, &run.ID)
		return c.HeadSha, c.HeadSha, err
	case run.Reason == enum.RunInput:
		in, err := s.q.InputForRun(ctx, run.ID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", "", err
		}
		if in.HeadSha != "" {
			return in.HeadSha, in.HeadSha, nil
		}
		if base, ok, err := s.continuedBase(ctx, run); err != nil || ok {
			return base, base, err
		}
	case run.Reason.Continues():
		if base, ok, err := s.continuedBase(ctx, run); err != nil || ok {
			return base, base, err
		}
	}
	wi, err := s.q.GetWorkItem(ctx, *run.WorkItemID)
	return wi.Base, wi.Base, err
}

// briefTicket fills an Engineer run's briefing: the ticket, the branch to commit on, what a
// follow-up run builds on, and the repository's pull request template for the change's pull
// request (D124).
func (s *Service) briefTicket(ctx context.Context, run runs.Run, repo runs.Repo, b *runs.Draft) error {
	wi, err := s.q.GetWorkItem(ctx, *run.WorkItemID)
	if err != nil {
		return err
	}
	b.Title = wi.Title
	b.Branch = BranchName(wi.ID, wi.Title)
	b.GitAuthorName, b.GitAuthorEmail = s.runs.Config().GitAuthorName, s.runs.Config().GitAuthorEmail
	b.Vars["Title"], b.Vars["Description"], b.Vars["Base"], b.Vars["Branch"] = wi.Title, wi.Description, b.Base, b.Branch
	switch {
	case run.Reason == enum.RunChecks:
		// A fix for failed checks: on the pull request's branch, with what failed (step 5b).
		c, err := s.q.CheckForRun(ctx, &run.ID)
		if err != nil {
			return err
		}
		pr, err := s.q.GetPullRequest(ctx, c.PullRequestID)
		if err != nil {
			return err
		}
		b.Vars["Checks"], b.Vars["Pull"] = checksBriefing(checksFrom(c), pr), fmt.Sprint(pr.Number)
	case run.Reason == enum.RunConflict:
		// A conflict fix (D133): the branch is rebased onto the current default branch, and the
		// files that got in the way are named for the Engineer to resolve.
		c, err := s.q.ConflictForRun(ctx, &run.ID)
		if err != nil {
			return err
		}
		pr, err := s.q.GetPullRequest(ctx, c.PullRequestID)
		if err != nil {
			return err
		}
		b.Rebase = c.HeadSha
		b.Vars["Pull"], b.Vars["Conflicts"] = fmt.Sprint(pr.Number), conflictBriefing(c)
	case run.Reason == enum.RunMoved:
		// The change couldn't be pushed because someone else pushed to the branch (D137): its
		// commits are replayed onto the branch's new head, where the run starts.
		if _, err := s.replay(ctx, run, b); err != nil {
			return err
		}
		if b.Vars["Moved"], err = s.movedText(ctx, run, wi, b.Base); err != nil {
			return err
		}
	case run.Reason == enum.RunInput:
		// A person sent the task back with their input (D136): on the task's commits, which are
		// the pushed branch's head, an earlier run's, or none yet. Commits that couldn't be
		// pushed because someone else pushed to the branch are replayed onto its head (D137).
		replayed, err := s.replay(ctx, run, b)
		if err != nil {
			return err
		}
		if b.Vars["Input"], err = s.inputText(ctx, run, wi, replayed); err != nil {
			return err
		}
	case run.Reason.Continues():
		// A run that goes on from an earlier one: on that run's commits, if it uploaded any,
		// told what was decided or answered since, or what QA asks for (D99, D100, D102).
		if _, b.Continue, err = s.continuedBase(ctx, run); err != nil {
			return err
		}
		if b.Vars["Continuation"], err = s.continuationText(ctx, run); err != nil {
			return err
		}
	}
	// Runs of the ticket that ended without its change being ready, for a run that starts from
	// the base one more time (D142): each with the handover the last run left, so the new one
	// doesn't try the same dead ends again.
	if b.Vars["Attempts"], err = s.earlierAttempts(ctx, wi); err != nil {
		return err
	}
	// The case the task belongs to, for the run to see how its change fits (D145).
	if b.Vars["Case"], err = s.CaseBrief(ctx, run); err != nil {
		return err
	}
	// The repositories related to this one, which the Engineer may read (D91).
	b.Vars["Neighbours"], err = s.runs.ReadsText(ctx, run.ID)
	if err != nil {
		return err
	}
	// The repository's pull request template, for the run to draft the change's pull request from
	// (D124). Where the run can't get one — the App isn't installed on the repository, or it has
	// no template — it proposes without one.
	if s.pullTemplates != nil {
		if tpl, err := s.pullTemplates(ctx, repo); err != nil {
			s.log.Warn("engineer: the repository's pull request template", "repo", repo.Name, "err", err)
		} else if tpl != "" {
			b.Vars["PullRequestTemplate"] = clipTemplate(tpl)
		}
	}
	return nil
}

// briefingTemplateSize is how much of a repository's pull request template an Engineer run's
// brief may show: enough to answer every section, not so much that it crowds the ticket out.
const briefingTemplateSize = 6000

// clipTemplate keeps at most briefingTemplateSize characters of a pull request template, to
// describe what an engineer can edit.
func clipTemplate(tpl string) string {
	runes := []rune(tpl)
	if len(runes) <= briefingTemplateSize {
		return tpl
	}
	return string(runes[:briefingTemplateSize]) + "\n…"
}

// engineerAgain starts the Engineer on the run's ticket again.
func (s *Service) engineerAgain(ctx context.Context, by core.User, run runs.Run) (runs.RetryResult, error) {
	r, err := s.StartEngineer(ctx, by, *run.WorkItemID)
	return runs.RetryResult{RunID: &r.ID}, err
}

// earlierAttempts is what an Engineer run that starts from the base is told about its ticket's
// earlier runs that ended without its change being ready: the newest at most three, each with
// the handover it left (D142), or a short why when it left none. A run that continues an earlier
// one sees that run's handover in its continuation instead.
func (s *Service) earlierAttempts(ctx context.Context, wi dbq.WorkItem) (string, error) {
	prior, err := s.q.RunsForWorkItem(ctx, &wi.ID)
	if err != nil {
		return "", err
	}
	var parts []string
	for _, r := range prior {
		if r.Status != enum.RunFailed && r.Status != enum.RunTimedOut && r.Status != enum.RunCancelled {
			continue
		}
		h := strings.TrimSpace(r.Handover)
		if h == "" {
			h = "It ended " + strings.ReplaceAll(string(r.Status), "_", " ") + "."
			if e := strings.TrimSpace(r.Error); e != "" {
				h += " " + e
			}
		}
		parts = append(parts, h)
		if len(parts) == 3 {
			break
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("These runs on this task ended without its change being ready; the newest first:\n")
	for _, p := range parts {
		b.WriteString("\n- " + p)
	}
	return b.String(), nil
}

func (s *Service) WorkItem(ctx context.Context, id uuid.UUID) (WorkItem, error) {
	wi, err := s.q.GetWorkItem(ctx, id)
	if err != nil {
		return WorkItem{}, core.NotFound(err)
	}
	return s.workItemFrom(ctx, wi)
}

func (s *Service) ListWorkItems(ctx context.Context, limit int) ([]WorkItem, error) {
	rows, err := s.q.ListWorkItems(ctx, int32(min(max(limit, 1), 200)))
	if err != nil {
		return nil, err
	}
	out := make([]WorkItem, 0, len(rows))
	for _, wi := range rows {
		w, err := s.workItemFrom(ctx, wi)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

func (s *Service) workItemFrom(ctx context.Context, wi dbq.WorkItem) (WorkItem, error) {
	repo, err := s.runs.Repo(ctx, wi.RepoID)
	if err != nil {
		return WorkItem{}, err
	}
	out := WorkItem{
		ID: wi.ID, CaseID: wi.CaseID, Repo: repo, Title: wi.Title, Description: wi.Description, Base: wi.Base, CreatedAt: wi.CreatedAt,
		FindingID: wi.FindingID, Automatic: wi.FindingID != nil && wi.CreatedBy == nil,
	}
	prior, err := s.q.RunsForWorkItem(ctx, &wi.ID)
	if err != nil {
		return out, err
	}
	if len(prior) > 0 {
		r := runs.RunFrom(prior[0])
		out.LatestRun = &r
	}
	cs, err := s.q.LatestChangeSetForWorkItem(ctx, wi.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		c := changeSetFrom(cs)
		if err := s.changeSetQA(ctx, &c); err != nil {
			return out, err
		}
		out.ChangeSet = &c
	}
	if out.Inputs, err = s.Inputs(ctx, wi.ID); err != nil {
		return out, err
	}
	prs, err := s.q.PullRequestsForWorkItem(ctx, &wi.ID)
	if err != nil {
		return out, err
	}
	out.PullRequests = []runs.PullRequest{}
	for _, p := range prs {
		pp := runs.PullRequestFrom(p)
		if pp.Checks, err = s.pullChecks(ctx, p.ID); err != nil {
			return out, err
		}
		if pp.Conflicts, pp.ConflictRun, err = s.pullConflicts(ctx, p.ID); err != nil {
			return out, err
		}
		out.PullRequests = append(out.PullRequests, pp)
	}
	pr, err := s.q.PullRequestForWorkItem(ctx, &wi.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		p := runs.PullRequestFrom(pr)
		if p.Checks, err = s.pullChecks(ctx, pr.ID); err != nil {
			return out, err
		}
		if p.Conflicts, p.ConflictRun, err = s.pullConflicts(ctx, pr.ID); err != nil {
			return out, err
		}
		out.PullRequest = &p
	}
	return out, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// BranchName is the branch an Engineer run commits on: zunft/<ticket>-<words of its title>.
func BranchName(workItem uuid.UUID, title string) string {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	name := "zunft/" + workItem.String()[:8]
	if slug != "" {
		name += "-" + slug
	}
	return name
}

// Change sets

type ChangeSet struct {
	ID         uuid.UUID            `json:"id"`
	RunID      uuid.UUID            `json:"runId"`
	WorkItemID uuid.UUID            `json:"workItemId"`
	Status     enum.ChangeSetStatus `json:"status" enum:"pending,checking,reviewing,ready,rejected,revised,question,empty,missing,paused,continued" doc:"paused: the run waits for a person's decision on its dependencies (D99); continued: a later run took it on, after those decisions or an answer to its question (D100); reviewing: QA reviews it before the ack; revised: QA asked for changes and a later run makes them (D102)"`
	Summary    string               `json:"summary"`
	// PRTitle and PRBody are the title and description the Engineer drafted for the change's pull
	// request, from the repository's template (D124). Empty where the run drafted none; the outbox
	// then fills the shape with the task, what the Engineer did and its tests.
	PRTitle  string `json:"prTitle"`
	PRBody   string `json:"prBody"`
	Question string `json:"question"`
	// Answer to the question, and who gave it when (D100); a later run continues from it.
	Answer      string     `json:"answer"`
	AnsweredBy  string     `json:"answeredBy"`
	AnsweredAt  *time.Time `json:"answeredAt"`
	Branch      string     `json:"branch"`
	BaseSHA     string     `json:"baseSha"`
	HeadSHA     string     `json:"headSha"`
	BundleSize  int        `json:"bundleSize"`
	TestCommand string     `json:"testCommand"`
	TestExit    *int       `json:"testExit" doc:"Exit code of the test command; null if it didn't run"`
	TestOutput  string     `json:"testOutput"`
	Files       []File     `json:"files"`
	Checks      []Check    `json:"checks"`
	// The diff, only where one change set is shown.
	Diff       string     `json:"diff,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	UploadedAt *time.Time `json:"uploadedAt"`
	CheckedAt  *time.Time `json:"checkedAt"`
	// MergedAt: when Zunft saw the pushed change on the default branch, or a person said it was
	// merged (D111). Only for a change pushed as a branch; a pull request says so itself.
	MergedAt *time.Time `json:"mergedAt" doc:"When the change pushed as a branch was seen on the default branch, or a person said it was merged"`
	// QA's review before the ack (D102), and how often QA asked for changes before this version.
	QA       *ChangeSetQA `json:"qa"`
	QARounds int          `json:"qaRounds"`
}

type File struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
}

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// changeSetFrom is a change set without its diffs, which are kept apart (ChangeSet reads them).
func changeSetFrom(c dbq.ChangeSet) ChangeSet {
	out := ChangeSet{
		ID: c.ID, RunID: c.RunID, WorkItemID: c.WorkItemID, Status: c.Status, Summary: c.Summary, Question: c.Question,
		PRTitle: c.PrTitle, PRBody: c.PrBody,
		Answer: c.Answer, AnsweredAt: c.AnsweredAt,
		Branch: c.Branch, BaseSHA: c.BaseSha, HeadSHA: c.HeadSha, BundleSize: int(c.BundleSize),
		TestCommand: c.TestCommand, TestOutput: c.TestOutput, CreatedAt: c.CreatedAt, UploadedAt: c.UploadedAt, CheckedAt: c.CheckedAt,
		MergedAt: c.MergedAt,
		Files:    []File{}, Checks: []Check{}, QARounds: int(c.QaRounds),
	}
	if c.TestExit != nil {
		n := int(*c.TestExit)
		out.TestExit = &n
	}
	_ = json.Unmarshal(c.Files, &out.Files)
	_ = json.Unmarshal(c.Checks, &out.Checks)
	return out
}

func (s *Service) ChangeSet(ctx context.Context, id uuid.UUID) (ChangeSet, error) {
	c, err := s.q.GetChangeSet(ctx, id)
	if err != nil {
		return ChangeSet{}, core.NotFound(err)
	}
	out := changeSetFrom(c)
	if c.AnsweredBy != nil {
		if out.AnsweredBy, err = s.q.UserDisplayName(ctx, *c.AnsweredBy); err != nil {
			return out, err
		}
	}
	// The diff is kept apart from the row, like the bundle: lists of change sets don't load it.
	diff, err := s.q.ChangeSetDiff(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.Diff = diff
	return out, s.changeSetQA(ctx, &out)
}

func (s *Service) ChangeSetForRun(ctx context.Context, runID uuid.UUID) (*ChangeSet, error) {
	c, err := s.q.ChangeSetForRun(ctx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := changeSetFrom(c)
	return &out, nil
}

// Bundle returns a change set's git bundle.
func (s *Service) Bundle(ctx context.Context, id uuid.UUID) ([]byte, error) {
	b, err := s.q.GetChangeSetBundle(ctx, id)
	return b, core.NotFound(err)
}

// Need is a change another repository needs so that the Engineer's change works.
type Need struct {
	Repo   string `json:"repo" jsonschema:"the other repository, by its name"`
	Change string `json:"change" jsonschema:"what must change there, and why your change needs it"`
}

// maxNeeds is how many other repositories one result may name.
const maxNeeds = 5

// What a person sees of the Engineer's texts without unfolding them in the UI (D121).
const (
	maxSummary  = 800
	maxQuestion = 800
)

// What the Engineer may propose for the change's pull request (D124): a title that fits
// GitHub's form, and a description a person reads before they review the change. The drafts
// stay suggestions; a person opens the pull request and holds the template.
const (
	maxPRTitle = 200
	maxPRBody  = 1500
)

// ResultInput is the submit_result tool's input.
type ResultInput struct {
	Summary   string `json:"summary" jsonschema:"what you changed and why, and how you tested it, in a few sentences: at most 800 characters"`
	Question  string `json:"question,omitempty" jsonschema:"only if you can't go on because something is unclear: what an engineer should decide, in at most 800 characters. Commit what you have first: a new run continues from your commits with the answer. Leave it out otherwise"`
	Elsewhere []Need `json:"elsewhere,omitempty" jsonschema:"only if another repository must change for your change to work: which one, and what. You change only your own repository; the Architect plans the rest"`
	// PRTitle and PRBody are the change's pull request, drafted from the repository's template
	// (the brief shows it). They are what a person reads before they review the change; short and
	// concise, and left out for a title that is the task's and a body Zunft fills itself.
	PRTitle string `json:"prTitle,omitempty" jsonschema:"the pull request's title you propose, at most 200 characters, plain text (no backticks). The repository's own style; leave it out to use the task's title"`
	PRBody  string `json:"prBody,omitempty" jsonschema:"the pull request's description you propose, short and concise: what changed, why, and how you tested it, in a few sentences or a short bullet list, at most 1500 characters. Answer the repository's template when the brief shows one; keep its headings. Leave it out only where the brief has no template"`
}

func (in ResultInput) Check() error {
	var problems []string
	if strings.TrimSpace(in.Summary) == "" {
		problems = append(problems, "summary is missing")
	} else if p, long := core.TooLong("summary", strings.TrimSpace(in.Summary), maxSummary); long {
		problems = append(problems, p)
	}
	if p, long := core.TooLong("question", strings.TrimSpace(in.Question), maxQuestion); long {
		problems = append(problems, p)
	}
	if p, long := core.TooLong("prTitle", strings.TrimSpace(in.PRTitle), maxPRTitle); long {
		problems = append(problems, p)
	}
	if p, long := core.TooLong("prBody", strings.TrimSpace(in.PRBody), maxPRBody); long {
		problems = append(problems, p)
	}
	if len(in.Elsewhere) > maxNeeds {
		problems = append(problems, fmt.Sprintf("elsewhere names at most %d repositories", maxNeeds))
	}
	for i, n := range in.Elsewhere {
		if r, c := strings.TrimSpace(n.Repo), strings.TrimSpace(n.Change); r == "" || len(r) > 200 || len(c) < 10 || len(c) > 2000 {
			problems = append(problems, fmt.Sprintf("elsewhere %d needs repo (the other repository's name) and change (what must change there, 10 to 2000 characters)", i))
		}
	}
	if len(problems) > 0 {
		return core.Invalid(strings.Join(problems, "; ") + ".")
	}
	return nil
}

// SubmitResult records what an Engineer run did. With a change, the runner then commits,
// bundles and uploads it; with a question, there's nothing to upload. What the run says another
// repository needs goes to the Architect, who plans it in the ticket's case (D112), unless the
// case has work in that repository already. Where nobody plans it, it is added to the summary
// for the people who review the change.
func (s *Service) SubmitResult(ctx context.Context, run runs.Run, in ResultInput) (ChangeSet, error) {
	if err := in.Check(); err != nil {
		return ChangeSet{}, err
	}
	status, question := enum.ChangeSetPending, strings.TrimSpace(in.Question)
	if question != "" {
		status = enum.ChangeSetQuestion
	}
	var out ChangeSet
	var covered []string
	err := s.runs.Submit(ctx, run, func(tx pgx.Tx, q *dbq.Queries) (runs.Submitted, error) {
		summary := strings.TrimSpace(in.Summary)
		if len(in.Elsewhere) > 0 {
			wi, err := q.GetWorkItem(ctx, *run.WorkItemID)
			if err != nil {
				return runs.Submitted{}, err
			}
			var left []string
			for _, need := range in.Elsewhere {
				f := FollowUp{Ticket: wi, Repo: strings.TrimSpace(need.Repo), Change: strings.TrimSpace(need.Change)}
				switch planned, err := s.followUp(ctx, tx, q, f); {
				case err != nil:
					return runs.Submitted{}, err
				case planned == Left:
					left = append(left, "- "+f.Repo+": "+f.Change)
				case planned == Covered:
					covered = append(covered, f.Repo)
				}
			}
			if len(left) > 0 {
				summary += "\n\nNeeded in other repositories, and not planned by Zunft:\n" + strings.Join(left, "\n")
			}
		}
		// Dependencies the run asked for wait for a person: the change waits too, and a new run
		// continues it once they decided (D99).
		if status == enum.ChangeSetPending {
			if paused, err := s.deps.PausesForDependencies(ctx, q, run); err != nil {
				return runs.Submitted{}, err
			} else if paused {
				status = enum.ChangeSetPaused
			}
		}
		rounds, err := qaRoundsFor(ctx, q, run)
		if err != nil {
			return runs.Submitted{}, err
		}
		c, err := q.InsertChangeSet(ctx, dbq.InsertChangeSetParams{
			RunID: run.ID, WorkItemID: *run.WorkItemID, Status: status, Summary: summary, Question: question,
			QaRounds: rounds, PrTitle: strings.TrimSpace(in.PRTitle), PrBody: strings.TrimSpace(in.PRBody),
		})
		if err != nil {
			return runs.Submitted{}, err
		}
		out = changeSetFrom(c)
		return runs.Submitted{Action: "change_set.submit", Target: c.ID.String(), Data: map[string]any{"status": status}}, nil
	}, runs.KindTicket)
	if err == nil {
		for _, name := range covered {
			s.runs.Note(ctx, run.ID, "The result names "+name+" as needing a change. The case has work in "+name+" already, so nothing more is planned for it.")
		}
	}
	return out, err
}

// Upload is what the runner sends after the agent submitted a change: the new commits as a
// git bundle (none if the agent committed nothing).
type Upload struct {
	Branch  string `json:"branch"`
	BaseSHA string `json:"baseSha"`
	HeadSHA string `json:"headSha"`
	Bundle  []byte `json:"-"`
	// Elsewhere names the related repositories whose checkouts the agent changed. Those changes
	// aren't kept: a ticket changes one repository (D112), and the Architect plans what the
	// others need.
	Elsewhere []string `json:"elsewhere"`
}

var sha = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ErrNothingToUpload: the run has no change set waiting for an upload.
var ErrNothingToUpload = errors.New("no change set waits for an upload")

func (s *Service) UploadChangeSet(ctx context.Context, run runs.Run, up Upload) (ChangeSet, error) {
	if s.cfg.MaxChangeSetBytes > 0 && int64(len(up.Bundle)) > s.cfg.MaxChangeSetBytes {
		return ChangeSet{}, core.Invalid(fmt.Sprintf("The bundle is %d bytes; at most %d are allowed.", len(up.Bundle), s.cfg.MaxChangeSetBytes))
	}
	if run.WorkItemID == nil {
		return ChangeSet{}, ErrNothingToUpload
	}
	wi, err := s.q.GetWorkItem(ctx, *run.WorkItemID)
	if err != nil {
		return ChangeSet{}, err
	}
	status := enum.ChangeSetChecking
	if len(up.Bundle) == 0 {
		status = enum.ChangeSetEmpty
	} else if !sha.MatchString(up.BaseSHA) || !sha.MatchString(up.HeadSHA) {
		return ChangeSet{}, core.Invalid("A bundle needs both commits.")
	} else if want := BranchName(wi.ID, wi.Title); up.Branch != want {
		return ChangeSet{}, core.Invalid("The bundle's branch must be " + want + ".")
	}
	var out ChangeSet
	var notes []string
	err = dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		notes = nil
		c, err := q.UploadChangeSet(ctx, dbq.UploadChangeSetParams{
			RunID: run.ID, Branch: up.Branch, BaseSha: up.BaseSHA, HeadSha: up.HeadSHA, BundleSize: int32(len(up.Bundle)),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNothingToUpload
		}
		if err != nil {
			return err
		}
		// A paused change and a question keep their status: their commits are kept, unchecked, for
		// the run that continues them.
		if c.Status == enum.ChangeSetPending {
			if c, err = moveChangeSet(ctx, q, c.ID, enum.ChangeSetPending, status); err != nil {
				return err
			}
		}
		out = changeSetFrom(c)
		// A ticket changes one repository (D112). What the run changed in another one isn't kept:
		// the Architect plans what that repository needs, as if the Engineer had said so.
		for _, name := range up.Elsewhere {
			planned, err := s.followUp(ctx, tx, q, FollowUp{Ticket: wi, Repo: name,
				Change: "The Engineer changed files in " + name + " while working on this task. That change wasn't kept, since a task changes one repository. Plan what " + name + " needs so that the task's change works."})
			if err != nil {
				return err
			}
			note := "The run also changed " + name + ". That isn't kept: a task changes one repository."
			switch planned {
			case Taken:
				note += " The Architect plans what " + name + " needs."
			case Covered:
				note += " The case has work in " + name + " already."
			}
			notes = append(notes, note)
		}
		if status == enum.ChangeSetEmpty {
			return nil
		}
		if err := q.InsertChangeSetBundle(ctx, dbq.InsertChangeSetBundleParams{ChangeSetID: c.ID, Bundle: up.Bundle}); err != nil {
			return err
		}
		if c.Status != enum.ChangeSetChecking {
			return nil // paused or a question
		}
		return s.queue.EnqueueChangeSetCheck(ctx, tx, c.ID)
	})
	if err == nil {
		for _, n := range notes {
			s.runs.Note(ctx, run.ID, n)
		}
	}
	if err == nil && status == enum.ChangeSetEmpty {
		// This task needed no change, so it is finished: the case's other changes may be reviewed.
		s.reviewsMayStart(ctx, out.WorkItemID)
	}
	return out, err
}

// ToCheck is what the worker needs to check a change set.
type ToCheck struct {
	ChangeSet ChangeSet
	Repo      runs.Repo
	Bundle    []byte
}

func (s *Service) ChangeSetToCheck(ctx context.Context, id uuid.UUID) (ToCheck, error) {
	c, err := s.ChangeSet(ctx, id)
	if err != nil {
		return ToCheck{}, err
	}
	wi, err := s.q.GetWorkItem(ctx, c.WorkItemID)
	if err != nil {
		return ToCheck{}, err
	}
	repo, err := s.runs.Repo(ctx, wi.RepoID)
	if err != nil {
		return ToCheck{}, err
	}
	out := ToCheck{ChangeSet: c, Repo: repo}
	if c.BundleSize > 0 {
		if out.Bundle, err = s.Bundle(ctx, id); err != nil {
			return out, err
		}
	}
	return out, nil
}

// FinishCheck stores the checks' outcome: rejected when one failed; else ready, or reviewing while
// QA reviews it before the ack (D102). QA starts on it once no task of its case is still being
// implemented (D113): at once, when this was the last one.
func (s *Service) FinishCheck(ctx context.Context, id uuid.UUID, checks []Check, files []File, diff string) (ChangeSet, error) {
	status := enum.ChangeSetReady
	for _, c := range checks {
		if !c.OK {
			status = enum.ChangeSetRejected
		}
	}
	if status == enum.ChangeSetReady && s.QABeforeAck() {
		status = enum.ChangeSetReviewing
	}
	if files == nil {
		files = []File{}
	}
	fb, _ := json.Marshal(files)
	cb, _ := json.Marshal(checks)
	var out ChangeSet
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if _, err := moveChangeSet(ctx, q, id, enum.ChangeSetChecking, status); err != nil {
			return core.NotFound(err)
		}
		c, err := q.RecordChangeSetCheck(ctx, dbq.RecordChangeSetCheckParams{ID: id, Files: fb, Checks: cb})
		if err != nil {
			return err
		}
		if diff != "" {
			if err := q.SetChangeSetDiff(ctx, dbq.SetChangeSetDiffParams{ChangeSetID: id, Diff: diff}); err != nil {
				return err
			}
		}
		out = changeSetFrom(c)
		return core.WriteAudit(ctx, q, core.SystemActor(), "change_set.check", id.String(), map[string]any{"status": status})
	})
	if err != nil {
		return out, err
	}
	note := checkNote(out.Status, checks)
	if status == enum.ChangeSetReviewing && s.reviewsMayStart(ctx, out.WorkItemID) == 0 {
		note = "Change set checked: all checks passed. QA reviews it once every task of its case is implemented."
	}
	s.runs.Note(ctx, out.RunID, note)
	return out, nil
}

func checkNote(status enum.ChangeSetStatus, checks []Check) string {
	if status == enum.ChangeSetReady {
		return "Change set checked: all checks passed."
	}
	if status == enum.ChangeSetReviewing {
		return "Change set checked: all checks passed. QA reviews it before the ack."
	}
	var failed []string
	for _, c := range checks {
		if !c.OK {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	return "Change set rejected. " + strings.Join(failed, " ")
}

// MarkChangeSetMissing marks a change set the run never uploaded.
func (s *Service) MarkChangeSetMissing(ctx context.Context, runID uuid.UUID) (bool, error) {
	cs, err := s.q.ChangeSetForRun(ctx, runID)
	if err == nil {
		_, err = moveChangeSet(ctx, s.q, cs.ID, enum.ChangeSetPending, enum.ChangeSetMissing)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // the run submitted nothing, or its change was uploaded
	}
	return err == nil, err
}

// continuedBase is the commit a run that continues a paused task starts from: the paused change's
// base, if the paused run uploaded commits.
func (s *Service) continuedBase(ctx context.Context, run runs.Run) (string, bool, error) {
	if run.ContinuesRunID == nil {
		return "", false, nil
	}
	cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && cs.BundleSize == 0) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return cs.BaseSha, true, nil
}

// RetryTickets starts the Engineer again on the tickets whose newest run failed, as r allows
// (D86). It returns how many it started.
func (s *Service) RetryTickets(ctx context.Context, r runs.Retry) (int, error) {
	if !s.runs.RoleOn(runs.RoleEngineer) || r.Times <= 0 {
		return 0, nil
	}
	started := 0
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		items, err := q.WorkItemsToRetry(ctx, dbq.WorkItemsToRetryParams{RetryAfter: dbq.Interval(r.After), Retries: int32(r.Times)})
		if err != nil {
			return err
		}
		for _, it := range items {
			wi, err := q.GetWorkItem(ctx, it.WorkItemID)
			if err != nil {
				return err
			}
			by := it.RunBy // who started the failed run, else who made the ticket; nobody for Zunft's own (D95)
			if by == nil {
				by = it.TicketBy
			}
			// A run on a person's input is tried again on that input (D136), and one that was
			// to put a change on top of what someone else pushed, on that (D137); any other
			// does the task from the start.
			var run runs.Run
			last, err := q.LatestRunForWorkItem(ctx, &wi.ID)
			if err != nil {
				return err
			}
			run, again, err := s.repeat(ctx, tx, q, by, runs.RetryActor, wi, last)
			if err != nil {
				return err
			}
			if !again {
				if run, err = s.QueueEngineer(ctx, tx, q, by, runs.RetryActor, wi); err != nil {
					return err
				}
			}
			if err := core.WriteAudit(ctx, q, runs.RetryActor, "run.retry", run.ID.String(),
				map[string]any{"workItem": wi.ID.String(), "retry": it.Failures, "of": r.Times}); err != nil {
				return err
			}
			started++
		}
		return nil
	})
	return started, err
}

// ContinueAfterDependencies starts the run that continues a paused Engineer task, once the run
// that paused it has ended and every decision on its dependencies is in, and their fetches are
// done. It does so once; it's called whenever one of those happens.
func (s *Service) ContinueAfterDependencies(ctx context.Context, runID uuid.UUID) error {
	run, err := s.runs.Run(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status == enum.RunQueued || run.Status == enum.RunRunning || run.Role != runs.RoleEngineer || run.WorkItemID == nil {
		return nil
	}
	if n, err := s.q.UnsettledDependencyRequestsForRun(ctx, runID); err != nil || n > 0 {
		return err
	}
	var next runs.Run
	err = dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		wi, err := q.GetWorkItem(ctx, *run.WorkItemID)
		if err != nil {
			return err
		}
		others, err := q.RunsForWorkItem(ctx, &wi.ID)
		if err != nil {
			return err
		}
		if len(others) > 0 && (others[0].Status == enum.RunQueued || others[0].Status == enum.RunRunning) {
			return nil // someone started it again meanwhile; the change stays paused
		}
		cs, err := q.ChangeSetForRun(ctx, runID)
		if err == nil {
			_, err = moveChangeSet(ctx, q, cs.ID, enum.ChangeSetPaused, enum.ChangeSetContinued)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // nothing paused, or continued already
		} else if err != nil {
			return err
		}
		next, err = s.queueEngineer(ctx, tx, q, nil, core.SystemActor(), wi, enum.RunDependencies, &runID)
		return err
	})
	if err != nil || next.ID == uuid.Nil {
		return err
	}
	s.runs.Note(ctx, runID, "Every decision on the dependencies is in: run "+next.ID.String()[:8]+" continues the task.")
	return nil
}
