package cases_test

import (
	"context"
	"log/slog"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/cases"
	"zunft/internal/core"
	"zunft/internal/findings"
	"zunft/internal/outbox"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

type queue struct{}

func (queue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error             { return nil }
func (queue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error  { return nil }
func (queue) EnqueueOutbox(context.Context, pgx.Tx, uuid.UUID) error          { return nil }
func (queue) EnqueueDependencyCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (queue) EnqueueDependencyFetch(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (queue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

type env struct {
	runs  *runs.Service
	cases *cases.Service
	user  core.User
	repo  runs.Repo
	other runs.Repo
}

func setup(t *testing.T) env {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	if err != nil {
		t.Fatal(err)
	}
	svc := runs.New(pool, runs.Config{
		Backend: "process", Harness: "crush", TokenBudget: 1000, QATimeout: time.Hour, EngineerTimeout: time.Hour,
		MaxChangeSetBytes: 1 << 20, AllowLocalRepos: true, QABeforeAck: true, ArchitectTimeout: time.Hour,
	}, queue{}, slog.Default())
	svc.WithDependencies(queue{})
	repo := func(name string) runs.Repo {
		dir := t.TempDir()
		if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		r, err := svc.AddRepo(t.Context(), u, runs.RepoInput{Name: name, Remote: dir})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ob := outbox.New(pool, svc, queue{}, nil, slog.Default())
	return env{runs: svc, cases: cases.New(pool, svc, ob, findings.New(pool), slog.Default()), user: u, repo: repo("billing-api"), other: repo("platform-gitops")}
}

func (e env) only(t *testing.T) cases.Case {
	t.Helper()
	all, err := e.cases.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("%d cases, want 1: %+v", len(all), all)
	}
	return all[0]
}

func stage(c cases.Case, name string) cases.CaseStage {
	for _, s := range c.Stages {
		if s.Name == name {
			return s
		}
	}
	return cases.CaseStage{}
}

// A ticket opens a case; another ticket can join it, in another repository. The case shows what
// waits for people (the Engineer's question) and where its tickets stand.
func TestCaseOfTickets(t *testing.T) {
	e := setup(t)
	wi, err := e.runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.ID != wi.CaseID || c.Kind != "task" || c.Title != "Verify webhook signatures" || c.CreatedBy != "Lena Hoffmann" || len(c.Tickets) != 1 {
		t.Fatalf("case = %+v", c)
	}
	if c.State != "pending" || c.Column != "implement" || c.Summary != "Waits for a model slot" || stage(c, "implement").State != "pending" {
		t.Errorf("queued: state %s, column %s, summary %q, stages %+v", c.State, c.Column, c.Summary, c.Stages)
	}

	// A second ticket in another repository joins the case.
	if _, err := e.runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.other.ID, Title: "Add the webhook secret", Case: &c.ID}); err != nil {
		t.Fatal(err)
	}
	// The first ticket's run asks a question.
	run, _, err := e.runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.State != "active" || c.Summary != "The Engineer is at work" {
		t.Errorf("running: %s, %q", c.State, c.Summary)
	}
	cs, err := e.runs.SubmitResult(t.Context(), run, runs.ResultInput{Summary: "Half there.", Question: "Skip the body rewrite, or log a copy?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if len(c.Tickets) != 2 || len(c.Repos) != 2 || !strings.Contains(strings.Join(c.Repos, ","), "platform-gitops") {
		t.Fatalf("tickets %d, repos %v", len(c.Tickets), c.Repos)
	}
	if len(c.Gates) != 1 || c.Gates[0].Kind != "question" || c.Gates[0].ID != cs.ID || *c.Gates[0].TicketID != wi.ID {
		t.Fatalf("gates = %+v", c.Gates)
	}
	if c.State != "you" || c.Summary != "Answer the Engineer's question" || stage(c, "implement").State != "you" || stage(c, "implement").Note != "0 of 2 done" {
		t.Errorf("question: state %s, summary %q, stages %+v", c.State, c.Summary, c.Stages)
	}

	// The answer continues the task in a new run: nothing waits for a person any more.
	if _, err := e.runs.AnswerQuestion(t.Context(), e.user, cs.ID, "Log a copy."); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); len(c.Gates) != 0 || c.State != "pending" {
		t.Errorf("answered: gates %+v, state %s", c.Gates, c.State)
	}
	d, err := e.cases.Detail(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, ev := range d.Timeline {
		texts = append(texts, ev.Who+" "+ev.Text)
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{"Lena Hoffmann opened the case", "Engineer started work", "Engineer asked: Skip the body rewrite", "Lena Hoffmann answered: Log a copy."} {
		if !strings.Contains(all, want) {
			t.Errorf("timeline lacks %q:\n%s", want, all)
		}
	}
}

// A case is done once everything in it shipped or was decided; a closed case stays closed.
func TestSettleAndClose(t *testing.T) {
	e := setup(t)
	wi, err := e.runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Nothing to do", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.SubmitResult(t.Context(), run, runs.ResultInput{Summary: "Already done."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.UploadChangeSet(t.Context(), run, runs.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.State != "done" || c.Column != "done" || c.Status != "open" || c.Summary != "No change needed" {
		t.Fatalf("before settling: %+v", c)
	}
	if err := e.cases.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != "done" || c.EndedAt == nil {
		t.Fatalf("settled: %+v", c)
	}
	// Running the Engineer again opens it again.
	if _, err := e.runs.StartEngineer(t.Context(), e.user, wi.ID); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != "open" || c.State != "pending" {
		t.Fatalf("again: %+v", c)
	}
	c, err := e.cases.Close(t.Context(), e.user, wi.CaseID, "Not worth it.")
	if err != nil || c.Status != "closed" || c.State != "closed" || c.ClosedBy != "Lena Hoffmann" || c.CloseReason != "Not worth it." {
		t.Fatalf("closed = %+v, %v", c, err)
	}
	if err := e.cases.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != "closed" {
		t.Errorf("settling reopened a closed case: %+v", c)
	}
	if _, err := e.runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "More", Case: &c.ID}); err == nil {
		t.Error("a ticket joined a closed case")
	}
}

// A review of a pull request is a case of its own.
func TestReviewCase(t *testing.T) {
	e := setup(t)
	rr, err := e.runs.CreateReviewRequest(t.Context(), e.user, runs.ReviewRequestInput{RepoID: e.repo.ID, Title: "Cache exchange rates", Base: "main", Head: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.ID != rr.CaseID || c.Kind != "review" || len(c.Reviews) != 1 || c.Column != "review" || c.Summary != "Being planned" {
		t.Fatalf("review case = %+v", c)
	}
	if len(c.Stages) != 2 || c.Stages[0].Name != "review" || c.Stages[1].Name != "post" {
		t.Errorf("stages = %+v", c.Stages)
	}
}

// QA reviews a ticket's change before the ack (D102): the case is in its Review stage until QA's
// verdict is in.
func TestTicketInReview(t *testing.T) {
	e := setup(t)
	wi, err := e.runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := e.runs.SubmitResult(t.Context(), run, runs.ResultInput{Summary: "Added Median."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.UploadChangeSet(t.Context(), run, runs.Upload{
		Branch: runs.BranchName(wi.ID, wi.Title), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if cs, err = e.runs.FinishCheck(t.Context(), cs.ID, []runs.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil || cs.Status != "reviewing" {
		t.Fatalf("checked = %+v, %v", cs, err)
	}
	c := e.only(t)
	if c.Column != "review" || c.State != "pending" || c.Summary != "QA waits for a model slot" || stage(c, "implement").State != "done" || stage(c, "review").State != "pending" {
		t.Errorf("in review: column %s, state %s, summary %q, stages %+v", c.Column, c.State, c.Summary, c.Stages)
	}
	full, err := e.runs.ChangeSet(t.Context(), cs.ID)
	if err != nil || full.QA == nil {
		t.Fatalf("QA = %+v, %v", full.QA, err)
	}
	qa, _, err := e.runs.Start(t.Context(), full.QA.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.State != "active" || c.Summary != "QA reviews the change" {
		t.Errorf("QA at work: %s, %q", c.State, c.Summary)
	}
	if _, err := e.runs.SubmitReview(t.Context(), qa, runs.ReviewInput{Verdict: "comment", Summary: "Fine; one nit."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Finish(t.Context(), qa.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	d, err := e.cases.Detail(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	var qaEvents []string
	for _, ev := range d.Timeline {
		if ev.Role == "qa" {
			qaEvents = append(qaEvents, ev.Text)
		}
	}
	if got := strings.Join(qaEvents, "; "); !strings.Contains(got, "commented on the change") || !strings.Contains(got, "started work") {
		t.Errorf("QA in the timeline: %s", got)
	}
}

// A case with the Architect's design: it waits in its Design stage, then for an engineer's
// approval, and the approved design's tickets carry it on (D103).
func TestDesignCase(t *testing.T) {
	e := setup(t)
	d, err := e.runs.CreateDesign(t.Context(), e.user, runs.DesignCreate{RepoID: e.repo.ID, Title: "Verify webhook signatures"})
	if err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.Design == nil || c.Column != "design" || c.State != "pending" || c.Stages[0].Name != "design" || c.Stages[0].Role != "architect" || stage(c, "implement").State != "pending" {
		t.Fatalf("drafting: column %s, state %s, stages %+v", c.Column, c.State, c.Stages)
	}
	run, _, err := e.runs.Start(t.Context(), d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.SubmitDesign(t.Context(), run, runs.DesignInput{
		Summary: "Verify where they arrive.", Recommended: 0,
		Options: []runs.DesignOption{{Title: "In the handler", Approach: "Check first.", Evidence: []runs.DesignEvidence{{Repo: "billing-api", Path: "h.go", Line: 1, Quote: "func Receive("}}}},
		Tickets: []runs.DesignTicket{
			{Title: "Verify signatures", Repo: "billing-api", Description: "Check it.", Done: []string{"401 for unsigned"}},
			{Title: "Mount the secret", Repo: "billing-api", Description: "Mount it.", Done: []string{"It's mounted"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	tc, err := e.runs.DesignRunEnded(t.Context(), run)
	if err != nil || tc == nil {
		t.Fatal(err)
	}
	if err := e.runs.ProposeDesign(t.Context(), tc.Version.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if len(c.Gates) != 1 || c.Gates[0].Kind != "design" || c.Gates[0].ID != d.ID || c.State != "you" || stage(c, "design").State != "you" {
		t.Fatalf("proposed: gates %+v, state %s", c.Gates, c.State)
	}
	if _, err := e.runs.ApproveDesign(t.Context(), e.user, d.ID, 0); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if len(c.Gates) != 0 || len(c.Tickets) != 2 || stage(c, "design").State != "done" || c.Column != "implement" || c.State != "pending" {
		t.Errorf("approved: gates %+v, tickets %d, column %s, state %s, stages %+v", c.Gates, len(c.Tickets), c.Column, c.State, c.Stages)
	}
	det, err := e.cases.Detail(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, ev := range det.Timeline {
		texts = append(texts, ev.Who+" "+ev.Text)
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{"Architect proposed 1 option and 2 tickets", "Lena Hoffmann approved the design; 2 tickets started", "Architect started work"} {
		if !strings.Contains(all, want) {
			t.Errorf("timeline lacks %q:\n%s", want, all)
		}
	}
}
