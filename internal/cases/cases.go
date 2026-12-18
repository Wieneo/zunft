// Package cases is the read model of cases (D101): a piece of work from its trigger to done, across
// agents and repositories. Its tickets, reviews and the decisions they wait for each live where they
// always did (runs, the outbox, dependency requests); this package puts them together per case and
// works out which stage it's at, what it waits for, and whether it's done.
package cases

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/outbox"
	"zunft/internal/pipeline"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

type Service struct {
	pool      *pgxpool.Pool
	q         *dbq.Queries
	runs      *runs.Service
	audit     *audit.Service
	architect *architect.Service
	engineer  *engineer.Service
	qa        *qa.Service
	deps      *dependencies.Service
	outbox    *outbox.Service
	findings  *findings.Store
	log       *slog.Logger
}

// New makes the service on the agents whose work cases are made of.
func New(pool *pgxpool.Pool, ag agents.Set, o *outbox.Service, f *findings.Store, log *slog.Logger) *Service {
	return &Service{pool: pool, q: dbq.New(pool), runs: ag.Runs, audit: ag.Audit, architect: ag.Architect, engineer: ag.Engineer, qa: ag.QA, deps: ag.Dependencies, outbox: o, findings: f, log: log}
}

// OpenInput is a change a person asks for: in a repository, for a finding or not, as a case of
// its own or in an open one.
type OpenInput struct {
	RepoID      uuid.UUID
	Title       string
	Description string
	Finding     *uuid.UUID
	Case        *uuid.UUID
}

// Opened is what a case was opened with.
type Opened struct {
	CaseID     uuid.UUID  `json:"caseId"`
	DesignID   *uuid.UUID `json:"designId" doc:"The Architect's design, which plans the case first"`
	WorkItemID *uuid.UUID `json:"workItemId" doc:"The task the Engineer started on at once: only where the Architect doesn't run"`
}

// Open opens a case for a change, or adds the change to an open one. The Architect plans it
// first: which repositories it touches, and a task for each (D112). Where the Architect doesn't
// run, the Engineer starts on the task as it was asked.
func (s *Service) Open(ctx context.Context, by core.User, in OpenInput) (Opened, error) {
	if s.architect.Plans() {
		d, err := s.architect.CreateDesign(ctx, by, architect.DesignCreate{RepoID: in.RepoID, Title: in.Title, Description: in.Description, Finding: in.Finding, Case: in.Case})
		if err != nil {
			return Opened{}, err
		}
		return Opened{CaseID: d.CaseID, DesignID: &d.ID}, nil
	}
	wi, err := s.engineer.CreateWorkItem(ctx, by, engineer.WorkItemInput{RepoID: in.RepoID, Title: in.Title, Description: in.Description, Start: true, Finding: in.Finding, Case: in.Case})
	if err != nil {
		return Opened{}, err
	}
	return Opened{CaseID: wi.CaseID, WorkItemID: &wi.ID}, nil
}

// Case is a case as people see it.
type Case struct {
	ID    uuid.UUID     `json:"id"`
	Kind  enum.CaseKind `json:"kind" enum:"task,finding,review" doc:"What started it: a person's request, a finding, or a person's pull request"`
	Title string        `json:"title"`
	// Status is open or done as the case's work says when it is read, and closed once a person
	// closed it. The stored status follows the work within a minute (Settle); read in between,
	// a case whose last task just ended is done, and not open with nothing left to do.
	Status enum.CaseStatus `json:"status" enum:"open,done,closed" doc:"open while work or a decision is left in it; done once none is; closed by a person"`
	// State is where it stands as a whole; Column is its earliest stage with work left, where the
	// pipeline shows it; Summary says it in a few words.
	State   pipeline.State `json:"state" enum:"you,active,ci,failed,pending,done,closed" doc:"you: a decision waits for a person, whatever else goes on in it; active: agents at work; ci: waits for CI or a merge"`
	Column  pipeline.Stage `json:"column" enum:"design,implement,review,ship,verify,done" doc:"The earliest stage with work left; for a case whose work is done and that waits for a decision, the stage of that decision; done only for a case that is done or closed"`
	Summary string         `json:"summary"`
	Repos   []string       `json:"repos"`
	// Finding is what started a case of kind finding.
	Finding *findings.Finding `json:"finding"`
	// Design is the Architect's design for the case, if it has one (D103).
	Design *CaseDesign `json:"design"`
	// Check is the newest check of a finding case's finding, once its work was done (D104).
	Check       *audit.FindingCheck `json:"check"`
	Stages      []CaseStage         `json:"stages"`
	Tickets     []CaseTicket        `json:"tickets"`
	Reviews     []CaseReview        `json:"reviews"`
	Gates       []CaseGate          `json:"gates"`
	CreatedBy   string              `json:"createdBy" doc:"Who opened it; empty when Zunft did"`
	CreatedAt   time.Time           `json:"createdAt"`
	UpdatedAt   time.Time           `json:"updatedAt" doc:"Its latest activity"`
	EndedAt     *time.Time          `json:"endedAt"`
	ClosedBy    string              `json:"closedBy"`
	CloseReason string              `json:"closeReason"`

	// verifying: the case's finding is checked again once its work is done (D104); needsCheck:
	// that time came and no check since, so Settle starts one; lastWork is when its tickets last
	// moved, which a check must be newer than.
	verifying, needsCheck bool
	// designs are all the case's designs, newest first; Design is the one to look at.
	designs  []architect.Design
	lastWork time.Time
}

// CaseStage is one step of a case, done by one agent, with its state across the case's tickets.
type CaseStage struct {
	Name  pipeline.Stage `json:"name" enum:"audit,design,implement,review,ship,post,verify"`
	Label string         `json:"label"`
	Role  string         `json:"role" doc:"The agent whose stage it is, or github"`
	State pipeline.State `json:"state" enum:"done,active,you,ci,failed,pending"`
	Note  string         `json:"note" doc:"With several tasks or reviews: how many of those that go through the stage are past it"`
	// Runs are the stage's runs that no task and no review of the case lists: the Auditor's that
	// last saw the finding (audit), the Architect's on each of the case's plans (design), the
	// Auditor's checks of the finding (verify). With the tasks' and the reviews' they are every
	// run of the case: its page is where each one's transcript is reached from (D114).
	Runs []StageRun `json:"runs,omitempty" doc:"The stage's runs that no task or review of the case lists, newest first: the audit that last saw the finding, the Architect's on the case's plans, the Auditor's checks of the finding; only where one case is shown"`
}

// StageRun is a run of a case's stage, with what it was for where the agent's name doesn't say.
type StageRun struct {
	runs.Run
	What string `json:"what" doc:"What the run was for, to read after the agent's name; empty where that says it"`
}

// CaseTicket is a ticket of the case, with where it stands.
type CaseTicket struct {
	engineer.WorkItem
	Outbox *outbox.Item `json:"outbox"`
	// Runs are all the runs on it, the Engineer's and QA's on its changes, newest first; only
	// where one case is shown, whose page lists them: a task has no page of its own.
	Runs   []runs.Run     `json:"runs,omitempty" doc:"Every run on the task, the Engineer's and QA's, newest first; only where one case is shown"`
	Stage  pipeline.Stage `json:"stage" enum:"implement,review,ship,done" doc:"Where its latest run and what that run handed in put it: a run that fixes a pushed change is in implement, and its change goes through review and ship again"`
	State  pipeline.State `json:"state" enum:"done,active,you,ci,failed,pending"`
	Status string         `json:"status" doc:"Where it stands, in a few words; for a run started on it again, what that run is for"`
}

// CaseReview is a review of a person's pull request in the case, with where it stands.
type CaseReview struct {
	qa.ReviewRequest
	Outbox *outbox.Item `json:"outbox"`
	// Runs are all of QA's runs on it, newest first; only where one case is shown.
	Runs   []runs.Run     `json:"runs,omitempty" doc:"Every run on the review, newest first; only where one case is shown"`
	Stage  pipeline.Stage `json:"stage" enum:"review,post,done"`
	State  pipeline.State `json:"state" enum:"done,active,you,ci,failed,pending"`
	Status string         `json:"status"`
}

// CaseDesign is the case's design with where it stands; Note says it in a few words (the
// design's own status stays its status).
type CaseDesign struct {
	architect.Design
	Stage pipeline.Stage `json:"stage" enum:"design,done"`
	State pipeline.State `json:"state" enum:"done,active,you,failed,pending"`
	Note  string         `json:"note"`
}

// CaseGate is a decision the case waits for. ID is what the decision is about: the outbox item (ack,
// fix, post, and pull: the push whose pull request a person opens), the change set (question) or
// the dependency request (dependencies).
type CaseGate struct {
	Kind      string         `json:"kind" enum:"design,ack,fix,pull,post,question,dependencies,holds" doc:"pull: the change is pushed and a person opens its pull request"`
	ID        uuid.UUID      `json:"id"`
	TicketID  *uuid.UUID     `json:"ticketId"`
	ReviewID  *uuid.UUID     `json:"reviewId"`
	Title     string         `json:"title" doc:"What to decide, in a few words"`
	Role      string         `json:"role" doc:"The agent that asks"`
	Stage     pipeline.Stage `json:"stage"`
	Repo      string         `json:"repo"`
	CreatedAt time.Time      `json:"createdAt"`
}

// pending is what waits for people across all cases, read once per listing.
type pending struct {
	pushes    map[uuid.UUID][]outbox.Item                    // by ticket
	posts     map[uuid.UUID][]outbox.Item                    // by review request
	deps      map[uuid.UUID][]dependencies.DependencyRequest // by ticket
	depsByRev map[uuid.UUID][]dependencies.DependencyRequest // by review request
	// depsOfCase are those of runs on the case itself, by case: the Architect's on a design, and
	// the Auditor's that checks the case's finding again.
	depsOfCase map[uuid.UUID][]dependencies.DependencyRequest
	questions  map[uuid.UUID]engineer.EngineerQuestion // by ticket
}

func (s *Service) pending(ctx context.Context) (pending, error) {
	p := pending{
		pushes: map[uuid.UUID][]outbox.Item{}, posts: map[uuid.UUID][]outbox.Item{},
		deps: map[uuid.UUID][]dependencies.DependencyRequest{}, depsByRev: map[uuid.UUID][]dependencies.DependencyRequest{},
		depsOfCase: map[uuid.UUID][]dependencies.DependencyRequest{},
		questions:  map[uuid.UUID]engineer.EngineerQuestion{},
	}
	items, err := s.outbox.Pending(ctx)
	if err != nil {
		return p, err
	}
	for _, it := range items {
		switch {
		case it.WorkItemID != nil:
			p.pushes[*it.WorkItemID] = append(p.pushes[*it.WorkItemID], it)
		case it.ReviewRequestID != nil:
			p.posts[*it.ReviewRequestID] = append(p.posts[*it.ReviewRequestID], it)
		}
	}
	deps, err := s.deps.WaitingDependencyRequests(ctx)
	if err != nil {
		return p, err
	}
	// Every request whose run belongs to a case is a decision of that case: one that no case
	// showed was counted for people and could be found nowhere (D125). The rest Work lists on
	// their own.
	for _, d := range deps {
		switch {
		case d.WorkItemID != nil:
			p.deps[*d.WorkItemID] = append(p.deps[*d.WorkItemID], d)
		case d.ReviewRequestID != nil:
			p.depsByRev[*d.ReviewRequestID] = append(p.depsByRev[*d.ReviewRequestID], d)
		case d.RunCaseID != nil:
			p.depsOfCase[*d.RunCaseID] = append(p.depsOfCase[*d.RunCaseID], d)
		}
	}
	qs, err := s.engineer.OpenQuestions(ctx)
	if err != nil {
		return p, err
	}
	for _, q := range qs {
		p.questions[q.WorkItemID] = q
	}
	return p, nil
}

// recentDays is how long an ended case stays in listings.
const recentDays = 7

// List returns the open cases and those that ended in the last week, newest first.
func (s *Service) List(ctx context.Context) ([]Case, error) {
	rows, err := s.q.ListCases(ctx, recentDays)
	if err != nil {
		return nil, err
	}
	p, err := s.pending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Case, 0, len(rows))
	for _, r := range rows {
		c, err := s.build(ctx, r, p)
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			// One case Zunft can't read doesn't take the others off the page: it is listed, and
			// says so.
			s.log.Error("cases: read a case", "case", r.ID, "err", err)
			c = unread(r)
		}
		out = append(out, c)
	}
	return out, nil
}

// unread is a case whose records Zunft couldn't read, as the list shows it: where it is, as far
// as its own row says, and that something is wrong with it.
func unread(r dbq.Case) Case {
	c := Case{
		ID: r.ID, Kind: r.Kind, Title: r.Title, Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: r.CreatedAt,
		EndedAt: r.EndedAt, CloseReason: r.CloseReason, Stages: []CaseStage{}, Tickets: []CaseTicket{}, Reviews: []CaseReview{}, Gates: []CaseGate{}, Repos: []string{},
		State: pipeline.StateFailed, Column: pipeline.StageImplement, Summary: "Zunft couldn't read this case; the server's log says why",
	}
	switch r.Status {
	case enum.CaseDone:
		c.State, c.Column = pipeline.StateDone, pipeline.StageDone
	case enum.CaseClosed:
		c.State, c.Column = pipeline.StateClosed, pipeline.StageDone
	}
	return c
}

// Get returns one case.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Case, error) {
	r, err := s.q.GetCase(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Case{}, core.ErrNotFound
	}
	if err != nil {
		return Case{}, err
	}
	return s.read(ctx, r)
}

// Find returns one case, named by its ID or by the start of it, as a case link or an
// open-case answer carries it: first 8 characters are enough, and a full ID reaches
// it exactly.
func (s *Service) Find(ctx context.Context, id string) (Case, error) {
	id = strings.TrimPrefix(strings.TrimSpace(id), "zunft/")
	if len(id) < 8 {
		return Case{}, core.Invalid("A case is named by its ID, or at least its first 8 characters.")
	}
	if u, err := uuid.Parse(id); err == nil {
		return s.Get(ctx, u)
	}
	r, err := s.q.CaseByPrefix(ctx, id[:min(len(id), 36)])
	if errors.Is(err, pgx.ErrNoRows) {
		return Case{}, core.ErrNotFound
	}
	if err != nil {
		return Case{}, err
	}
	return s.read(ctx, r)
}

// read is a case as people see it: what belongs to it across the agents, its stage and
// what it waits for. Get and Find share it once the row is read.
func (s *Service) read(ctx context.Context, r dbq.Case) (Case, error) {
	p, err := s.pending(ctx)
	if err != nil {
		return Case{}, err
	}
	return s.build(ctx, r, p)
}

func (s *Service) build(ctx context.Context, r dbq.Case, p pending) (Case, error) {
	c := Case{
		ID: r.ID, Kind: r.Kind, Title: r.Title, Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: r.CreatedAt,
		EndedAt: r.EndedAt, CloseReason: r.CloseReason, Tickets: []CaseTicket{}, Reviews: []CaseReview{}, Gates: []CaseGate{}, Repos: []string{},
	}
	if r.CreatedBy != nil {
		c.CreatedBy, _ = s.q.CaseUserName(ctx, *r.CreatedBy)
	}
	if r.ClosedBy != nil {
		c.ClosedBy, _ = s.q.CaseUserName(ctx, *r.ClosedBy)
	}
	if r.FindingID != nil {
		if f, err := s.findings.Get(ctx, *r.FindingID); err == nil {
			c.Finding = &f
		} else if !errors.Is(err, core.ErrNotFound) {
			return c, err
		}
	}
	// The Architect's design comes first: its tickets start when every quote was found, or when
	// an engineer approves it (D103, D112). A case can have more than one: what a ticket needed
	// in another repository is planned as a follow-up. Each that waits is a decision of its own.
	designs, err := s.architect.DesignsForCase(ctx, r.ID)
	if err != nil {
		return c, err
	}
	c.designs = designs
	for _, d := range designs {
		if d.Status == enum.DesignProposed {
			c.Gates = append(c.Gates, CaseGate{Kind: "design", ID: d.ID, Title: "Approve the Architect's design", Role: runs.RoleArchitect, Stage: pipeline.StageDesign, Repo: d.Repo.Name, CreatedAt: designAt(d)})
		}
		c.addRepo(d.Repo.Name)
		c.touch(d.CreatedAt, d.LatestRun, nil)
		if d.DecidedAt != nil && d.DecidedAt.After(c.UpdatedAt) {
			c.UpdatedAt = *d.DecidedAt
		}
	}
	if d := current(designs); d != nil {
		st := deriveDesign(*d)
		c.Design = &CaseDesign{Design: *d, Stage: st.Stage, State: st.State, Note: st.Status}
	}
	c.Gates = append(c.Gates, caseGates(r.ID, p)...)
	wis, err := s.q.WorkItemsForCase(ctx, r.ID)
	if err != nil {
		return c, err
	}
	// A pushed branch waits for its merge in a case that is still open, and only while the case's
	// finding is: once that is gone or dismissed, nothing is left to wait for (D111).
	awaitsMerge := r.Status == enum.CaseOpen && (c.Finding == nil || c.Finding.Status == enum.FindingNew || c.Finding.Status == enum.FindingAcknowledged)
	tasks := make([]pipeline.Task, 0, len(wis))
	for _, w := range wis {
		wi, err := s.engineer.WorkItem(ctx, w.ID)
		if err != nil {
			return c, err
		}
		t := CaseTicket{WorkItem: wi}
		if wi.ChangeSet != nil {
			if t.Outbox, err = s.outbox.ForChangeSet(ctx, wi.ChangeSet.ID); err != nil {
				return c, err
			}
		}
		// What is recorded of the task, with what the Engineer's side doesn't know: the push of
		// the change its latest run handed in, and the decisions on its dependencies.
		task := wi.Task()
		if task.Change != nil {
			task.Push = t.Outbox.Push()
		}
		task.Dependencies, task.AwaitsMerge = len(p.deps[wi.ID]), awaitsMerge
		tasks = append(tasks, task)
		c.Gates = append(c.Gates, ticketGates(wi, task, t.Outbox, p)...)
		c.Tickets = append(c.Tickets, t)
		c.worked(wi, t.Outbox)
		c.addRepo(wi.Repo.Name)
		c.touch(wi.CreatedAt, wi.LatestRun, t.Outbox)
	}
	for i, st := range pipeline.Standings(tasks) {
		c.Tickets[i].Stage, c.Tickets[i].State, c.Tickets[i].Status = st.Stage, st.State, st.Status
	}
	rrs, err := s.q.ReviewRequestsForCase(ctx, r.ID)
	if err != nil {
		return c, err
	}
	for _, x := range rrs {
		rr, err := s.qa.ReviewRequest(ctx, x.ID)
		if err != nil {
			return c, err
		}
		v := CaseReview{ReviewRequest: rr}
		if rr.Review != nil {
			if v.Outbox, err = s.outbox.ForReview(ctx, rr.Review.ID); err != nil {
				return c, err
			}
		}
		gates := reviewGates(rr, p)
		st := deriveReview(rr, v.Outbox, gates)
		v.Stage, v.State, v.Status = st.Stage, st.State, st.Status
		c.Gates = append(c.Gates, gates...)
		c.Reviews = append(c.Reviews, v)
		c.addRepo(rr.Repo.Name)
		c.touch(rr.CreatedAt, rr.LatestRun, v.Outbox)
	}
	// A finding's case ends once the Auditor no longer sees the finding (D104).
	if c.Kind == enum.CaseKindFinding && c.Finding != nil && s.runs.RoleOn(runs.RoleAuditor) {
		if c.Check, err = s.audit.LatestFindingCheck(ctx, r.ID); err != nil {
			return c, err
		}
		c.verifying = true
	}
	slices.SortFunc(c.Gates, func(a, b CaseGate) int { return a.CreatedAt.Compare(b.CreatedAt) })
	c.deriveCase()
	// The case says what its work says: done once nothing is left in it, open while something
	// is. The row follows within a minute (Settle), which goes by the row and by c.State.
	switch {
	case c.Status == enum.CaseOpen && c.State == pipeline.StateDone && !c.needsCheck:
		c.Status = enum.CaseDone
		if c.EndedAt == nil {
			c.EndedAt = &c.UpdatedAt
		}
	case c.Status == enum.CaseDone && c.State != pipeline.StateDone:
		c.Status, c.EndedAt = enum.CaseOpen, nil
	}
	return c, nil
}

// worked moves lastWork to the ticket's latest run, push, merge of a pushed branch, or pull
// request merged or closed.
func (c *Case) worked(wi engineer.WorkItem, ob *outbox.Item) {
	later := func(t *time.Time) {
		if t != nil && t.After(c.lastWork) {
			c.lastWork = *t
		}
	}
	if wi.LatestRun != nil {
		later(wi.LatestRun.FinishedAt)
	}
	if ob != nil {
		later(ob.FinishedAt)
	}
	if wi.ChangeSet != nil {
		later(wi.ChangeSet.MergedAt)
	}
	for i := range wi.PullRequests {
		if p := &wi.PullRequests[i]; p.State != enum.PullOpen {
			later(&p.UpdatedAt)
		}
	}
}

func (c *Case) addRepo(name string) {
	if !slices.Contains(c.Repos, name) {
		c.Repos = append(c.Repos, name)
	}
}

// touch moves UpdatedAt to the latest of what happened.
func (c *Case) touch(created time.Time, run *runs.Run, ob *outbox.Item) {
	later := func(t *time.Time) {
		if t != nil && t.After(c.UpdatedAt) {
			c.UpdatedAt = *t
		}
	}
	later(&created)
	if run != nil {
		later(&run.CreatedAt)
		later(run.StartedAt)
		later(run.FinishedAt)
	}
	if ob != nil {
		later(&ob.CreatedAt)
		later(ob.DecidedAt)
		later(ob.FinishedAt)
	}
}

// Close closes a case a person doesn't want worked on any more.
func (s *Service) Close(ctx context.Context, by core.User, id uuid.UUID, reason string) (Case, error) {
	reason = strings.TrimSpace(reason)
	if len(reason) > 1000 {
		return Case{}, core.Invalid("The reason must be at most 1000 characters.")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.CloseCase(ctx, dbq.CloseCaseParams{ID: id, ClosedBy: &by.ID, CloseReason: reason}); errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.GetCase(ctx, id); gerr != nil {
				return core.ErrNotFound
			}
			return core.Invalid("The case is closed already.")
		} else if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "case.close", id.String(), map[string]any{"reason": reason})
	})
	if err != nil {
		return Case{}, err
	}
	return s.Get(ctx, id)
}

// Settle records which cases are done: every ticket shipped and every review posted, or decided
// otherwise. A case that was done and has something new going on is open again. It looks at the
// cases Work lists: the open ones, and those done in the last week, so its work doesn't grow with
// every case that ever ended.
func (s *Service) Settle(ctx context.Context) error {
	ids, err := s.q.CasesToSettle(ctx, recentDays)
	if err != nil {
		return err
	}
	p, err := s.pending(ctx)
	if err != nil {
		return err
	}
	// One case that can't be settled doesn't keep the others from it: each is tried, and the
	// errors come back together.
	var failed []error
	for _, id := range ids {
		if err := s.settle(ctx, id, p); err != nil {
			if ctx.Err() != nil {
				return err
			}
			failed = append(failed, fmt.Errorf("case %s: %w", id, err))
		}
	}
	return errors.Join(failed...)
}

func (s *Service) settle(ctx context.Context, id uuid.UUID, p pending) error {
	r, err := s.q.GetCase(ctx, id)
	if err != nil {
		return err
	}
	c, err := s.build(ctx, r, p)
	if err != nil {
		return err
	}
	switch {
	case r.Status == enum.CaseOpen && c.needsCheck:
		// Everything in the finding's case is done: the Auditor checks the finding again.
		if _, cerr := s.audit.StartFindingCheck(ctx, nil, id, c.Finding.ID); cerr != nil {
			s.log.Warn("cases: check the finding again", "case", id, "err", cerr)
		}
	case r.Status == enum.CaseOpen && c.State == pipeline.StateDone:
		_, err = s.q.EndCase(ctx, id)
	case r.Status == enum.CaseDone && c.State != pipeline.StateDone:
		_, err = s.q.ReopenCase(ctx, id)
	}
	return err
}

// Recheck asks the Auditor to check the case's finding again (D104), e.g. after it said the
// finding still holds and someone changed something outside Zunft.
func (s *Service) Recheck(ctx context.Context, by core.User, id uuid.UUID) (Case, error) {
	r, err := s.q.GetCase(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Case{}, core.ErrNotFound
	}
	if err != nil {
		return Case{}, err
	}
	if r.Kind != enum.CaseKindFinding || r.FindingID == nil {
		return Case{}, core.Invalid("Only a finding's case has a finding to check.")
	}
	if r.Status == enum.CaseClosed {
		return Case{}, core.Invalid("The case is closed.")
	}
	if c, err := s.audit.LatestFindingCheck(ctx, id); err != nil {
		return Case{}, err
	} else if c != nil && c.Status == enum.FindingCheckChecking {
		return Case{}, core.Invalid("The Auditor checks it already.")
	}
	if _, err := s.audit.StartFindingCheck(ctx, &by, id, *r.FindingID); err != nil {
		return Case{}, err
	}
	return s.Get(ctx, id)
}
