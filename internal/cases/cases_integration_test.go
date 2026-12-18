package cases_test

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/cases"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/outbox"
	"zunft/internal/pipeline"
	"zunft/internal/qa"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type queue struct{ runstest.NoQueue }

type env struct {
	pool     *pgxpool.Pool
	findings *findings.Store
	runs     agents.Set
	cases    *cases.Service
	outbox   *outbox.Service
	user     core.User
	repo     runs.Repo
	other    runs.Repo
}

func setup(t *testing.T) env {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	if err != nil {
		t.Fatal(err)
	}
	svc := agents.New(pool, agents.Config{
		Runs:      runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true},
		Architect: architect.Config{Timeout: time.Hour},
		Engineer:  engineer.Config{Timeout: time.Hour, MaxChangeSetBytes: 1 << 20, QABeforeAck: true},
		QA:        qa.Config{Timeout: time.Hour},
	}, queue{}, slog.Default())
	svc.Dependencies.Enable(queue{})
	repo := func(name string) runs.Repo {
		dir := t.TempDir()
		if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		r, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: name, Remote: dir})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ob := outbox.New(pool, svc, queue{}, nil, slog.Default())
	store := findings.New(pool)
	return env{pool: pool, findings: store, runs: svc, cases: cases.New(pool, svc, ob, store, slog.Default()), outbox: ob, user: u, repo: repo("billing-api"), other: repo("platform-gitops")}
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

// everyRunListed checks that the case's page can reach every run of the case: each one is listed
// under its task, its review or its stage (D114). It returns the case as its page gets it.
func (e env) everyRunListed(t *testing.T, id uuid.UUID) cases.CaseDetail {
	t.Helper()
	d, err := e.cases.Detail(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[uuid.UUID]bool{}
	for _, s := range d.Stages {
		for _, r := range s.Runs {
			listed[r.ID] = true
		}
	}
	for _, tk := range d.Tickets {
		for _, r := range tk.Runs {
			listed[r.ID] = true
		}
	}
	for _, v := range d.Reviews {
		for _, r := range v.Runs {
			listed[r.ID] = true
		}
	}
	rows, err := e.pool.Query(t.Context(), `SELECT r.id, r.role, r.status FROM runs r
		WHERE r.design_id IN (SELECT id FROM designs WHERE case_id = $1)
		   OR r.work_item_id IN (SELECT id FROM work_items WHERE case_id = $1)
		   OR r.review_request_id IN (SELECT id FROM review_requests WHERE case_id = $1)
		   OR r.finding_check_id IN (SELECT id FROM finding_checks WHERE case_id = $1)
		   OR r.change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id WHERE w.case_id = $1)`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var run uuid.UUID
		var role, status string
		if err := rows.Scan(&run, &role, &status); err != nil {
			t.Fatal(err)
		}
		n++
		if !listed[run] {
			t.Errorf("the case's page lists no way to the %s run %s (%s)", role, run, status)
		}
	}
	if n == 0 {
		t.Error("the case has no runs to list")
	}
	return d
}

func stage(c cases.Case, name pipeline.Stage) cases.CaseStage {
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
	wi, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.ID != wi.CaseID || c.Kind != enum.CaseKindTask || c.Title != "Verify webhook signatures" || c.CreatedBy != "Lena Hoffmann" || len(c.Tickets) != 1 {
		t.Fatalf("case = %+v", c)
	}
	if c.State != "pending" || c.Column != "implement" || c.Summary != "Waits for a model slot" || stage(c, "implement").State != "pending" {
		t.Errorf("queued: state %s, column %s, summary %q, stages %+v", c.State, c.Column, c.Summary, c.Stages)
	}

	// A second ticket in another repository joins the case.
	if _, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.other.ID, Title: "Add the webhook secret", Case: &c.ID}); err != nil {
		t.Fatal(err)
	}
	// The first ticket's run asks a question.
	run, _, err := e.runs.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.State != "active" || c.Summary != "The Engineer is at work" {
		t.Errorf("running: %s, %q", c.State, c.Summary)
	}
	cs, err := e.runs.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Half there.", Question: "Skip the body rewrite, or log a copy?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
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
	if _, err := e.runs.Engineer.AnswerQuestion(t.Context(), e.user, cs.ID, "Log a copy."); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); len(c.Gates) != 0 || c.State != "pending" {
		t.Errorf("answered: gates %+v, state %s", c.Gates, c.State)
	}
	d := e.everyRunListed(t, c.ID)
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

// Find names a case by its ID or by the start of it, as a case link does, and refuses a name
// that can't be one.
func TestFindCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if _, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Start: true}); err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if got, err := e.cases.Find(ctx, c.ID.String()); err != nil || got.ID != c.ID || got.Title != "Verify webhook signatures" || len(got.Tickets) != 1 {
		t.Fatalf("Find by its id = %+v, %v", got, err)
	}
	// A branch name carries the start of the id after zunft/; the first 8 characters are enough.
	if got, err := e.cases.Find(ctx, "zunft/"+c.ID.String()[:8]); err != nil || got.ID != c.ID || got.Title != "Verify webhook signatures" {
		t.Fatalf("Find by its first 8 characters = %+v, %v", got, err)
	}
	if _, err := e.cases.Find(ctx, strings.Repeat("f", 12)); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("an unknown id: %v", err)
	}
	_, err := e.cases.Find(ctx, c.ID.String()[:7])
	if _, ok := errors.AsType[*core.ValidationError](err); !ok {
		t.Errorf("a too-short id: %v", err)
	}
}

// A case is done once everything in it shipped or was decided; a closed case stays closed.
func TestSettleAndClose(t *testing.T) {
	e := setup(t)
	wi, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Nothing to do", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Already done."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	// Read before the row is settled, the case is done already, as its work says: a case with
	// nothing left has no lane in the pipeline, so as an open one it would be on no tab of Work.
	var stored enum.CaseStatus
	if err := e.pool.QueryRow(t.Context(), "SELECT status FROM cases WHERE id = $1", wi.CaseID).Scan(&stored); err != nil || stored != enum.CaseOpen {
		t.Fatalf("the row before settling: %s, %v", stored, err)
	}
	if c := e.only(t); c.State != "done" || c.Column != "done" || c.Status != enum.CaseDone || c.EndedAt == nil || c.Summary != "No change needed" {
		t.Fatalf("before settling: %+v", c)
	}
	if err := e.cases.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(t.Context(), "SELECT status FROM cases WHERE id = $1", wi.CaseID).Scan(&stored); err != nil || stored != enum.CaseDone {
		t.Fatalf("the row after settling: %s, %v", stored, err)
	}
	if c := e.only(t); c.Status != enum.CaseDone || c.EndedAt == nil {
		t.Fatalf("settled: %+v", c)
	}
	// Running the Engineer again opens it again.
	if _, err := e.runs.Engineer.StartEngineer(t.Context(), e.user, wi.ID); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != enum.CaseOpen || c.State != "pending" {
		t.Fatalf("again: %+v", c)
	}
	c, err := e.cases.Close(t.Context(), e.user, wi.CaseID, "Not worth it.")
	if err != nil || c.Status != enum.CaseClosed || c.State != "closed" || c.ClosedBy != "Lena Hoffmann" || c.CloseReason != "Not worth it." {
		t.Fatalf("closed = %+v, %v", c, err)
	}
	if err := e.cases.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != enum.CaseClosed {
		t.Errorf("settling reopened a closed case: %+v", c)
	}
	if _, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "More", Case: &c.ID}); err == nil {
		t.Error("a ticket joined a closed case")
	}
}

// Settling looks at open cases and at those done in the last week: one that ended long ago stays
// done, however its tickets look.
func TestSettleLeavesOldCases(t *testing.T) {
	e := setup(t)
	wi, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Nothing to do", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Already done."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.cases.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Its run is at work again and has handed in nothing, without anything having opened the case.
	if _, err := e.pool.Exec(t.Context(), "DELETE FROM change_sets WHERE run_id = $1", run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE runs SET status = 'running', finished_at = NULL, submitted_at = NULL WHERE id = $1", run.ID); err != nil {
		t.Fatal(err)
	}
	// The row's status: what a case reads as follows its work at once, whatever its age.
	status := func() enum.CaseStatus {
		t.Helper()
		if err := e.cases.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		var stored enum.CaseStatus
		if err := e.pool.QueryRow(t.Context(), "SELECT status FROM cases WHERE id = $1", wi.CaseID).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE cases SET ended_at = now() - interval '30 days' WHERE id = $1", wi.CaseID); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != enum.CaseDone {
		t.Errorf("a case that ended a month ago is %s after settling, want done", got)
	}
	if _, err := e.pool.Exec(t.Context(), "UPDATE cases SET ended_at = now() - interval '1 day' WHERE id = $1", wi.CaseID); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != enum.CaseOpen {
		t.Errorf("a case that ended yesterday is %s after settling, want open", got)
	}
}

// A review of a pull request is a case of its own.
func TestReviewCase(t *testing.T) {
	e := setup(t)
	rr, err := e.runs.QA.CreateReviewRequest(t.Context(), e.user, qa.ReviewRequestInput{RepoID: e.repo.ID, Title: "Cache exchange rates", Base: "main", Head: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.ID != rr.CaseID || c.Kind != enum.CaseKindReview || len(c.Reviews) != 1 || c.Column != "review" || c.Summary != "Being planned" {
		t.Fatalf("review case = %+v", c)
	}
	if len(c.Stages) != 2 || c.Stages[0].Name != "review" || c.Stages[1].Name != "post" {
		t.Errorf("stages = %+v", c.Stages)
	}
}

// A review's post that waits in the Inbox is withdrawn when its pull request ends (D131): the
// case shows the review as not posted, its timeline says why, and settling ends the case.
func TestReviewPostWithdrawn(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	rr, err := e.runs.QA.CreateReviewRequest(ctx, e.user, qa.ReviewRequestInput{RepoID: e.repo.ID, Title: "Cache exchange rates", Base: "main", Head: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	// QA reviewed it; the post waits in the Inbox.
	if err := e.runs.QA.StartReview(ctx, rr.ID, uuid.Nil, time.Now().Add(-time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	rr, err = e.runs.QA.ReviewRequest(ctx, rr.ID)
	if err != nil || rr.LatestRun == nil {
		t.Fatalf("started: %+v, %v", rr, err)
	}
	run, _, err := e.runs.Runs.Start(ctx, rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.QA.SubmitReview(ctx, run, qa.ReviewInput{Verdict: "request_changes", Summary: "Formats euros but drops the cents."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	rr, err = e.runs.QA.ReviewRequest(ctx, rr.ID)
	if err != nil || rr.Review == nil {
		t.Fatalf("reviewed: %+v, %v", rr, err)
	}
	// The post was proposed, as the outbox does for a pull request on GitHub (step 5b).
	var item uuid.UUID
	if err := e.pool.QueryRow(ctx, `INSERT INTO outbox_items (kind, status, title, target, review_id, review_request_id, run_id)
		VALUES ('post_review', 'pending', 'Post QA''s review on billing-api#12', 'billing-api', $1, $2, $3) RETURNING id`,
		rr.Review.ID, rr.ID, run.ID).Scan(&item); err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if v := c.Reviews[0]; v.Stage != "post" || v.State != "you" || v.Status != "QA's review waits to be posted" {
		t.Fatalf("waiting: %s, %s, %q", v.Stage, v.State, v.Status)
	}
	if len(c.Gates) != 1 || c.Gates[0].Kind != "post" || c.Gates[0].ID != item {
		t.Fatalf("gates: %+v", c.Gates)
	}

	// The pull request merged: the pending post is withdrawn, and the case can end.
	if err := e.outbox.WithdrawReviewPosts(ctx, rr.ID, "pull request #12 merged"); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if v := c.Reviews[0]; v.Stage != "done" || v.State != "done" || v.Status != "Not posted" {
		t.Fatalf("withdrawn: %s, %s, %q", v.Stage, v.State, v.Status)
	}
	if len(c.Gates) != 0 || c.State != "done" || c.Column != "done" {
		t.Fatalf("after the withdrawal: gates %+v, state %s, column %s", c.Gates, c.State, c.Column)
	}
	d := e.everyRunListed(t, c.ID)
	seen := false
	for _, ev := range d.Timeline {
		if ev.Text == "didn't post QA's review" && ev.Detail == "pull request #12 merged" {
			seen = true
		}
	}
	if !seen {
		t.Errorf("the timeline doesn't say why the review wasn't posted: %+v", d.Timeline)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c, err := e.cases.Get(ctx, rr.CaseID); err != nil || c.Status != enum.CaseDone || c.EndedAt == nil {
		t.Errorf("the case didn't end: %s, %v", c.Status, err)
	}
}

// QA reviews a ticket's change before the ack (D102): the case is in its Review stage until QA's
// verdict is in.
func TestTicketInReview(t *testing.T) {
	e := setup(t)
	wi, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := e.runs.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Added Median."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{
		Branch: engineer.BranchName(wi.ID, wi.Title), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if cs, err = e.runs.Engineer.FinishCheck(t.Context(), cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil || cs.Status != enum.ChangeSetReviewing {
		t.Fatalf("checked = %+v, %v", cs, err)
	}
	c := e.only(t)
	if c.Column != "review" || c.State != "pending" || c.Summary != "QA waits for a model slot" || stage(c, "implement").State != "done" || stage(c, "review").State != "pending" {
		t.Errorf("in review: column %s, state %s, summary %q, stages %+v", c.Column, c.State, c.Summary, c.Stages)
	}
	full, err := e.runs.Engineer.ChangeSet(t.Context(), cs.ID)
	if err != nil || full.QA == nil {
		t.Fatalf("QA = %+v, %v", full.QA, err)
	}
	qaRun, _, err := e.runs.Runs.Start(t.Context(), full.QA.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.State != "active" || c.Summary != "QA reviews the change" {
		t.Errorf("QA at work: %s, %q", c.State, c.Summary)
	}
	if _, err := e.runs.QA.SubmitReview(t.Context(), qaRun, qa.ReviewInput{Verdict: "comment", Summary: "Fine; one nit."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(t.Context(), qaRun.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	d := e.everyRunListed(t, c.ID)
	// The case's detail lists the task's runs, the Engineer's and QA's, newest first: the case's
	// page shows them, since a task has no page of its own.
	if rs := d.Tickets[0].Runs; len(rs) != 2 || rs[0].ID != qaRun.ID || rs[0].Role != "qa" || rs[1].ID != run.ID || rs[1].Role != "engineer" {
		t.Errorf("the task's runs = %+v", rs)
	}
	if c = e.only(t); len(c.Tickets[0].Runs) != 0 {
		t.Errorf("the list of cases carries each task's runs: %d", len(c.Tickets[0].Runs))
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

// A checked change waits for QA until no task of its case is still being implemented (D113): the
// case says so, and stays in Implement with the task that is.
func TestReviewWaitsForTheOtherTasks(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Read GREETING", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.other.ID, Title: "Set GREETING", Start: true, Case: &wi.CaseID}); err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(ctx, wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Reads it."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{
		Branch: engineer.BranchName(wi.ID, wi.Title), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.FinishCheck(ctx, cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	var waiting cases.CaseTicket
	for _, tk := range c.Tickets {
		if tk.ID == wi.ID {
			waiting = tk
		}
	}
	if waiting.Stage != "review" || waiting.State != "pending" || waiting.Status != "QA waits for the case's other tasks" {
		t.Errorf("the checked task: %s, %s, %q", waiting.Stage, waiting.State, waiting.Status)
	}
	if c.Column != "implement" || stage(c, "review").State != "pending" {
		t.Errorf("the case: column %s, stages %+v", c.Column, c.Stages)
	}
}

// readyChange runs a ticket's change through to ready, and proposes the case's pushes as the
// check worker would (a case's decisions come together).
func (e env) readyChange(t *testing.T, svc agents.Set, ob *outbox.Service, wi engineer.WorkItem) {
	t.Helper()
	ctx := t.Context()
	if wi.LatestRun == nil {
		t.Fatalf("the ticket has no run: %+v", wi)
	}
	run := *wi.LatestRun
	var err error
	if run.Status == enum.RunQueued {
		run, _, err = svc.Runs.Start(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	cs, err := svc.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Reads it."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Engineer.UploadChangeSet(ctx, run, engineer.Upload{
		Branch: engineer.BranchName(wi.ID, wi.Title), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Engineer.FinishCheck(ctx, cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := ob.ProposeCaseChanges(ctx, wi.ID); err != nil {
		t.Fatal(err)
	}
}

// A case's pushes are proposed together once all its tasks are done: a ready change of a task
// whose case still has one being implemented produces no ack gate, and once the last task's
// change is ready too, the case's ack gates appear together, each under its own ticket's
// repository.
func TestPushGatesWaitForTheCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	// The Engineer without QA before the ack: a checked change is ready at once.
	alone := agents.New(e.pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{runs.RoleEngineer}}, Engineer: engineer.Config{Timeout: time.Hour}}, queue{}, slog.Default())
	ob := outbox.New(e.pool, alone, queue{}, nil, slog.Default())

	one, err := alone.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Read GREETING", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	two, err := alone.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.other.ID, Title: "Set GREETING", Start: true, Case: &one.CaseID})
	if err != nil {
		t.Fatal(err)
	}
	// The second task is at work while the first's change becomes ready: no ack gate yet.
	twoRun, _, err := alone.Runs.Start(ctx, two.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	two.LatestRun = &twoRun
	e.readyChange(t, alone, ob, one)
	c := e.only(t)
	if len(c.Gates) != 0 {
		t.Fatalf("a ready change in a case whose other task is at work has gates %+v; want none", c.Gates)
	}
	// The card says what the ready change waits for, and counts the tasks, which are two.
	if tk := c.Tickets[0]; tk.Stage != "ship" || tk.State != "pending" || tk.Status != "The push waits for the case's other tasks" {
		t.Errorf("the ready change: %s, %s, %q", tk.Stage, tk.State, tk.Status)
	}
	if c.Column != "implement" || stage(c, "implement").Note != "1 of 2 done" || stage(c, "ship").Note != "0 of 2 done" {
		t.Errorf("the case: column %s, stages %+v", c.Column, c.Stages)
	}

	// The second task's change is ready now: the case is through, and both ack gates appear
	// together, each naming its own ticket's repository.
	e.readyChange(t, alone, ob, two)
	c = e.only(t)
	var ack []cases.CaseGate
	for _, g := range c.Gates {
		if g.Kind == "ack" {
			ack = append(ack, g)
		}
	}
	if len(ack) != 2 {
		t.Fatalf("gates = %+v; want the two ack decisions", c.Gates)
	}
	repos := []string{ack[0].Repo, ack[1].Repo}
	slices.Sort(repos)
	if repos[0] != "billing-api" || repos[1] != "platform-gitops" {
		t.Errorf("the ack decisions name %v; want billing-api and platform-gitops, each under its own ticket", repos)
	}
	ids := []uuid.UUID{*ack[0].TicketID, *ack[1].TicketID}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	want := []uuid.UUID{one.ID, two.ID}
	slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if ids[0] != want[0] || ids[1] != want[1] {
		t.Errorf("the ack decisions are under tickets %v; want %v", ids, want)
	}

	// Once only: proposing again adds no decision.
	if err := ob.ProposeCaseChanges(ctx, two.ID); err != nil {
		t.Fatal(err)
	}
	if err := ob.ProposeWaitingChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); len(c.Gates) != 2 {
		t.Errorf("asked again: %d ack gates, want 2", len(c.Gates))
	}
}

// A person's input on a task (D136) is part of its case's story: the case's page gets the input
// with the task, and the timeline says who sent the task back with what, and that the push that
// waited was taken back.
func TestInputInTheCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	alone := agents.New(e.pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{runs.RoleEngineer}}, Engineer: engineer.Config{Timeout: time.Hour}}, queue{}, slog.Default())
	ob := outbox.New(e.pool, alone, queue{}, nil, slog.Default())
	wi, err := alone.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Show cents", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	e.readyChange(t, alone, ob, wi)
	c := e.only(t)
	if len(c.Gates) != 1 || c.Gates[0].Kind != "ack" {
		t.Fatalf("gates = %+v; want the ack of the push", c.Gates)
	}

	run, err := ob.SendBack(ctx, e.user, wi.ID, "Round to cents, not to euros.")
	if err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if len(c.Gates) != 0 || c.Column != "implement" || c.Summary != "Waits for a model slot, to go on with Lena Hoffmann's input" {
		t.Errorf("after the input: column %s, summary %q, gates %+v", c.Column, c.Summary, c.Gates)
	}
	d := e.everyRunListed(t, c.ID)
	if in := d.Tickets[0].Inputs; len(in) != 1 || in[0].Text != "Round to cents, not to euros." || in[0].By != "Lena Hoffmann" || in[0].RunID != run.ID || in[0].RejectedPush {
		t.Errorf("the task's inputs = %+v", in)
	}
	var sent, took bool
	for _, ev := range d.Timeline {
		switch ev.Text {
		case "sent the task back to the Engineer":
			sent = ev.Role == "person" && ev.Who == "Lena Hoffmann" && ev.Detail == "Round to cents, not to euros." && ev.RunID != nil && *ev.RunID == run.ID
		case "took back the push to billing-api":
			took = ev.Role == "zunft" && strings.Contains(ev.Detail, "Lena Hoffmann sent the task back")
		}
	}
	if !sent || !took {
		t.Errorf("the timeline: input %v, push taken back %v: %+v", sent, took, d.Timeline)
	}
}

// Sending a task back ends what its runs asked to fetch and nobody decided yet (D136): the task
// doesn't wait for a decision on dependencies of work it no longer does, the Engineer's or QA's.
// A request that is decided stays as it is.
func TestInputCancelsUndecidedDependencies(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Cache exchange rates", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(ctx, wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Caches them."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{
		Branch: engineer.BranchName(wi.ID, wi.Title), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.FinishCheck(ctx, cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	full, err := e.runs.Engineer.ChangeSet(ctx, cs.ID)
	if err != nil || full.QA == nil {
		t.Fatalf("QA = %+v, %v", full.QA, err)
	}
	// The Engineer's run and QA's on its change each ask for something nobody decided; one of
	// the Engineer's is approved already.
	mine, qas := e.asks(t, run.ID, "go mod vendor"), e.asks(t, full.QA.RunID, "go mod download")
	decided := e.asks(t, run.ID, "go mod tidy")
	if _, err := e.pool.Exec(ctx, `UPDATE dependency_requests SET status = 'approved', decided_by = $2, decided_at = now() WHERE id = $1`, decided, e.user.ID); err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.State != "you" || c.Summary != "Approve dependencies: go mod vendor, and 1 more" || len(c.Gates) != 2 {
		t.Fatalf("before the input: state %s, summary %q, gates %+v", c.State, c.Summary, c.Gates)
	}

	if _, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Cache them for an hour, not a day."); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if c.Summary != "Waits for a model slot, to go on with Lena Hoffmann's input" || len(c.Gates) != 0 || c.State == "you" {
		t.Errorf("after the input: state %s, summary %q, gates %+v", c.State, c.Summary, c.Gates)
	}
	status := func(id uuid.UUID) (s string) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT status FROM dependency_requests WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if a, b, d := status(mine), status(qas), status(decided); a != "cancelled" || b != "cancelled" || d != "approved" {
		t.Errorf("the requests: the Engineer's %s, QA's %s, the decided one %s; want cancelled, cancelled, approved", a, b, d)
	}
	if _, err := e.runs.Dependencies.DecideDependencies(ctx, e.user, mine, true, ""); err == nil {
		t.Error("a cancelled request can still be decided")
	}
}

// A case with the Architect's design whose quote Zunft didn't find: it waits in its Design stage,
// then for an engineer's approval, and the approved design's tickets carry it on (D103, D112).
func TestDesignCase(t *testing.T) {
	e := setup(t)
	d, err := e.runs.Architect.CreateDesign(t.Context(), e.user, architect.DesignCreate{RepoID: e.repo.ID, Title: "Verify webhook signatures"})
	if err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.Design == nil || c.Column != "design" || c.State != "pending" || c.Stages[0].Name != "design" || c.Stages[0].Role != "architect" || stage(c, "implement").State != "pending" {
		t.Fatalf("drafting: column %s, state %s, stages %+v", c.Column, c.State, c.Stages)
	}
	// The Architect's run is reached from the case's page from the start, while it still waits.
	if rs := stage(e.everyRunListed(t, c.ID).Case, "design").Runs; len(rs) != 1 || rs[0].ID != d.LatestRun.ID || rs[0].Status != enum.RunQueued || rs[0].What != "" {
		t.Fatalf("the design stage's runs while the Architect waits: %+v", rs)
	}
	run, _, err := e.runs.Runs.Start(t.Context(), d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Architect.SubmitDesign(t.Context(), run, architect.DesignInput{
		Summary: "Verify where they arrive.", Recommended: 0,
		Options: []architect.DesignOption{{Title: "In the handler", Approach: "Check first.", Evidence: []architect.DesignEvidence{{Repo: "billing-api", Path: "h.go", Line: 1, Quote: "func Receive("}}}},
		Tickets: []architect.DesignTicket{
			{Title: "Verify signatures", Repo: "billing-api", Description: "Check it, and mount the secret.", Done: []string{"401 for unsigned"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	tc, err := e.runs.Architect.DesignRunEnded(t.Context(), run)
	if err != nil || tc == nil {
		t.Fatal(err)
	}
	if err := e.runs.Architect.ProposeDesign(t.Context(), tc.Version.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if len(c.Gates) != 1 || c.Gates[0].Kind != "design" || c.Gates[0].ID != d.ID || c.State != "you" || stage(c, "design").State != "you" {
		t.Fatalf("proposed: gates %+v, state %s", c.Gates, c.State)
	}
	if _, err := e.runs.Architect.ApproveDesign(t.Context(), e.user, d.ID, 0); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if len(c.Gates) != 0 || len(c.Tickets) != 1 || stage(c, "design").State != "done" || c.Column != "implement" || c.State != "pending" {
		t.Errorf("approved: gates %+v, tickets %d, column %s, state %s, stages %+v", c.Gates, len(c.Tickets), c.Column, c.State, c.Stages)
	}
	det := e.everyRunListed(t, c.ID)
	if rs := stage(det.Case, "design").Runs; len(rs) != 1 || rs[0].ID != run.ID || rs[0].Status != enum.RunSucceeded {
		t.Errorf("the design stage's runs: %+v", rs)
	}
	var texts []string
	for _, ev := range det.Timeline {
		texts = append(texts, ev.Who+" "+ev.Text)
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{"Architect proposed 1 option and 1 task", "Lena Hoffmann approved the design; 1 task started", "Architect started work"} {
		if !strings.Contains(all, want) {
			t.Errorf("timeline lacks %q:\n%s", want, all)
		}
	}
}

// Asking for a change opens a case that starts with the Architect's plan (D112); where the
// Architect doesn't run, the Engineer starts on the task as it was asked.
func TestOpenCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	o, err := e.cases.Open(ctx, e.user, cases.OpenInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Description: "Unsigned webhooks are accepted."})
	if err != nil || o.DesignID == nil || o.WorkItemID != nil {
		t.Fatalf("opened = %+v, %v", o, err)
	}
	c := e.only(t)
	if c.ID != o.CaseID || c.Design == nil || c.Design.Ask != "Unsigned webhooks are accepted." || c.Column != "design" || len(c.Tickets) != 0 {
		t.Fatalf("the case: column %s, design %+v, tickets %d", c.Column, c.Design, len(c.Tickets))
	}
	// More for the same case is planned too, in the case.
	more, err := e.cases.Open(ctx, e.user, cases.OpenInput{RepoID: e.other.ID, Title: "Mount the webhook secret", Case: &o.CaseID})
	if err != nil || more.CaseID != o.CaseID || more.DesignID == nil || *more.DesignID == *o.DesignID {
		t.Fatalf("added = %+v, %v", more, err)
	}

	// Without the Architect: the Engineer at once.
	alone := agents.New(e.pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{runs.RoleEngineer}}, Engineer: engineer.Config{Timeout: time.Hour}}, queue{}, slog.Default())
	direct := cases.New(e.pool, alone, outbox.New(e.pool, alone, queue{}, nil, slog.Default()), e.findings, slog.Default())
	d, err := direct.Open(ctx, e.user, cases.OpenInput{RepoID: e.repo.ID, Title: "Rotate the secret"})
	if err != nil || d.DesignID != nil || d.WorkItemID == nil {
		t.Fatalf("without the Architect = %+v, %v", d, err)
	}
	wi, err := alone.Engineer.WorkItem(ctx, *d.WorkItemID)
	if err != nil || wi.CaseID != d.CaseID || wi.LatestRun == nil || wi.LatestRun.Role != "engineer" {
		t.Errorf("its task: %+v, %v", wi, err)
	}
}

// A finding's case ends only once the Auditor no longer sees the finding (D104): when its work is
// done, Settle starts a check; a finding that still holds waits for a person; once it's gone,
// the case is done.
func TestFindingCaseVerified(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if _, _, err := e.findings.Report(ctx, []string{"auditor:security"}, &e.repo.ID, []findings.Result{{
		Detector: "auditor:security", Fingerprint: "webhooks", Domain: "code", Severity: "high",
		Title: "Webhooks are accepted unsigned", Explanation: "The handler never checks X-Signature.",
		Evidence: []findings.Evidence{{Label: "the handler", Path: "internal/webhooks/handler.go", Line: 42, Snippet: "body, _ := io.ReadAll(r.Body)"}},
	}}); err != nil {
		t.Fatal(err)
	}
	open, err := e.findings.OpenInRepo(ctx, e.repo.ID)
	if err != nil || len(open) != 1 {
		t.Fatalf("findings = %v, %v", open, err)
	}
	f := open[0]
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Finding: &f.ID, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.runs.Runs.Start(ctx, wi.LatestRun.ID)
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "It's verified already."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if c.Column != "verify" || c.State != "pending" || stage(c, "verify").State != "pending" || c.Check != nil {
		t.Fatalf("work done: column %s, state %s, stages %+v, check %+v", c.Column, c.State, c.Stages, c.Check)
	}
	// The case has one task: no stage counts tasks, and the check of the finding isn't one.
	for _, st := range c.Stages {
		if st.Name != "audit" && st.Note != "" {
			t.Errorf("stage %s of a case with one task notes %q", st.Name, st.Note)
		}
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if c.Status != enum.CaseOpen || c.Check == nil || c.Check.Status != enum.FindingCheckChecking || c.Check.Run == nil || c.Check.Run.Role != "auditor" || c.Summary != "The Auditor waits for a model slot" {
		t.Fatalf("after settling: status %s, check %+v, summary %q", c.Status, c.Check, c.Summary)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if checks, _ := e.runs.Audit.FindingChecks(ctx, c.ID); len(checks) != 1 {
		t.Fatalf("settling again started another check: %d", len(checks))
	}

	// The check: its briefing, and its answer that the finding still holds.
	check, _, err := e.runs.Runs.Start(ctx, c.Check.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.runs.Runs.Briefing(ctx, check)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Webhooks are accepted unsigned", "internal/webhooks/handler.go:42", "body, _ := io.ReadAll(r.Body)", "Verify webhook signatures", "`zunft_submit_check`"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the check's prompt lacks %q", want)
		}
	}
	if !b.ReadOnly || !strings.Contains(b.Reminder, "submit_check") {
		t.Errorf("briefing: read-only %v, reminder %q", b.ReadOnly, b.Reminder)
	}
	if _, err := e.runs.Audit.SubmitFindingCheck(ctx, check, audit.FindingCheckInput{Holds: true, Reason: "Still reads the body unchecked."}); err == nil {
		t.Error("holding without a place must be refused")
	}
	// The Auditor names the file as its sandbox has it; the check keeps the path in the repository.
	if _, err := e.runs.Audit.SubmitFindingCheck(ctx, check, audit.FindingCheckInput{Holds: true, Reason: "Still reads the body unchecked.", Path: "/home/agent/work/repo/internal/webhooks/handler.go", Line: 44, Quote: "body, _ := io.ReadAll(r.Body)"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, check.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if c.State != "you" || len(c.Gates) != 1 || c.Gates[0].Kind != "holds" || c.Gates[0].ID != c.Check.ID || stage(c, "verify").State != "you" {
		t.Fatalf("holds: state %s, gates %+v", c.State, c.Gates)
	}
	if c.Check.Path != "internal/webhooks/handler.go" {
		t.Errorf("the check's path = %q, want the path in the repository", c.Check.Path)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.Status != enum.CaseOpen {
		t.Errorf("a case whose finding holds ended: %s", c.Status)
	}

	// Someone fixed it outside Zunft and asks again; this time it's gone.
	if c, err = e.cases.Recheck(ctx, e.user, c.ID); err != nil || c.Check.Status != enum.FindingCheckChecking || c.Check.CreatedBy != "Lena Hoffmann" {
		t.Fatalf("recheck = %+v, %v", c.Check, err)
	}
	if _, err := e.cases.Recheck(ctx, e.user, c.ID); err == nil {
		t.Error("a second check while one runs must be refused")
	}
	check2, _, err := e.runs.Runs.Start(ctx, c.Check.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Audit.SubmitFindingCheck(ctx, check2, audit.FindingCheckInput{Reason: "The handler verifies the HMAC first now."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, check2.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.findings.Get(ctx, f.ID); got.Status != enum.FindingResolved || !strings.Contains(got.Reason, "verifies the HMAC") {
		t.Errorf("the finding = %s, %q", got.Status, got.Reason)
	}
	if c = e.only(t); c.State != "done" || stage(c, "verify").State != "done" {
		t.Errorf("gone: state %s, stages %+v", c.State, c.Stages)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.Status != enum.CaseDone {
		t.Errorf("the case didn't end: %s", c.Status)
	}
	// Both checks' runs are reached from the verify stage, the newer one first.
	d := e.everyRunListed(t, c.ID)
	if rs := stage(d.Case, "verify").Runs; len(rs) != 2 || rs[0].ID != check2.ID || rs[1].ID != check.ID || rs[0].What != "checked the finding again" {
		t.Errorf("the verify stage's runs: %+v", rs)
	}
	var texts []string
	for _, ev := range d.Timeline {
		texts = append(texts, ev.Who+" "+ev.Text)
	}
	all := strings.Join(texts, "\n")
	for _, want := range []string{"Auditor checked the finding again: it still holds", "Lena Hoffmann asked the Auditor to check the finding again", "Auditor checked the finding again: it's gone"} {
		if !strings.Contains(all, want) {
			t.Errorf("timeline lacks %q:\n%s", want, all)
		}
	}
}

// A check whose run ended without saying fails; the case shows it.
func TestFindingCheckFails(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if _, _, err := e.findings.Report(ctx, []string{"auditor:security"}, &e.repo.ID, []findings.Result{{
		Detector: "auditor:security", Fingerprint: "x", Domain: "code", Severity: "high", Title: "A risk", Explanation: "It's risky.",
	}}); err != nil {
		t.Fatal(err)
	}
	open, _ := e.findings.OpenInRepo(ctx, e.repo.ID)
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Fix the risk", Finding: &open[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	chk, err := e.runs.Audit.StartFindingCheck(ctx, nil, wi.CaseID, open[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.runs.Runs.Start(ctx, chk.Run.ID)
	run, err = e.runs.Runs.Finish(ctx, run.ID, enum.RunFailed, "The agent ended without submitting its result.")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runs.Audit.FindingCheckRunEnded(ctx, run); err != nil {
		t.Fatal(err)
	}
	got, _ := e.runs.Audit.LatestFindingCheck(ctx, wi.CaseID)
	if got.Status != enum.FindingCheckFailed || !strings.Contains(got.Reason, "without submitting") {
		t.Errorf("check = %+v", got)
	}
}

// pushed makes the ticket's change one that was acked and pushed as a branch, without a pull
// request: what the outbox leaves behind for a repository that isn't on GitHub.
func (e env) pushed(t *testing.T, wi engineer.WorkItem, sha string) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	run, _, err := e.runs.Runs.Start(ctx, wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Fixed."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	var cs uuid.UUID
	if err := e.pool.QueryRow(ctx, `UPDATE change_sets SET status = 'ready', branch = 'zunft/fix', head_sha = $2, bundle_size = 10 WHERE work_item_id = $1 RETURNING id`, wi.ID, sha).Scan(&cs); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO outbox_items (kind, status, title, target, change_set_id, work_item_id, finished_at)
		VALUES ('push_change_set', 'done', 'Push the change', 'billing-api', $1, $2, now())`, cs, wi.ID); err != nil {
		t.Fatal(err)
	}
	return cs
}

// A change pushed as a branch isn't on the default branch until someone merges it (D111). Its
// task waits for that, and the Auditor checks the case's finding only afterwards: checked before,
// it would still see the finding, and the case would say the fix failed.
func TestPushedBranchWaitsForItsMerge(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if _, _, err := e.findings.Report(ctx, []string{"auditor:security"}, &e.repo.ID, []findings.Result{{
		Detector: "auditor:security", Fingerprint: "webhooks", Domain: "code", Severity: "high",
		Title: "Webhooks are accepted unsigned", Explanation: "The handler never checks X-Signature.",
	}}); err != nil {
		t.Fatal(err)
	}
	open, _ := e.findings.OpenInRepo(ctx, e.repo.ID)
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Finding: &open[0].ID, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.MarkMerged(ctx, e.user, wi.ID); err == nil {
		t.Error("a task without a pushed change was marked merged")
	}
	sha := strings.Repeat("ab", 20)
	e.pushed(t, wi, sha)

	c := e.only(t)
	if tk := c.Tickets[0]; tk.Stage != "ship" || tk.State != "ci" || tk.Status != "Pushed, waits for a merge into main" {
		t.Fatalf("pushed: %s, %s, %q", tk.Stage, tk.State, tk.Status)
	}
	if c.Column != "ship" || c.State != "ci" || stage(c, "verify").State != "pending" || len(c.Gates) != 0 {
		t.Fatalf("pushed: column %s, state %s, stages %+v, gates %+v", c.Column, c.State, c.Stages, c.Gates)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.Status != enum.CaseOpen || c.Check != nil {
		t.Fatalf("settling before the merge: status %s, check %+v", c.Status, c.Check)
	}

	// A fetch that doesn't show the commit on main changes nothing; one that does is the merge.
	var asked []engineer.Landing
	on := func(yes bool) func(context.Context, engineer.Landing) bool {
		return func(_ context.Context, l engineer.Landing) bool {
			asked = append(asked, l)
			return yes
		}
	}
	if n, err := e.runs.Engineer.SeeMerges(ctx, e.repo.ID, on(false)); err != nil || n != 0 {
		t.Fatalf("not merged yet: %d, %v", n, err)
	}
	if len(asked) != 1 || asked[0] != (engineer.Landing{RepoID: e.repo.ID, DefaultBranch: "main", Commit: sha}) {
		t.Fatalf("asked about %+v", asked)
	}
	if n, err := e.runs.Engineer.SeeMerges(ctx, e.other.ID, on(true)); err != nil || n != 0 {
		t.Errorf("a fetch of another repository: %d, %v", n, err)
	}
	if n, err := e.runs.Engineer.SeeMerges(ctx, e.repo.ID, on(true)); err != nil || n != 1 {
		t.Fatalf("merged: %d, %v", n, err)
	}
	if n, err := e.runs.Engineer.SeeMerges(ctx, e.repo.ID, on(true)); err != nil || n != 0 {
		t.Errorf("seen once already: %d, %v", n, err)
	}
	c = e.only(t)
	if tk := c.Tickets[0]; tk.Stage != "done" || tk.Status != "Merged into main" || tk.ChangeSet.MergedAt == nil {
		t.Fatalf("merged: %s, %q, %+v", tk.Stage, tk.Status, tk.ChangeSet.MergedAt)
	}
	if c.Column != "verify" {
		t.Fatalf("merged: column %s, state %s", c.Column, c.State)
	}
	// Now the Auditor checks the finding again.
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c = e.only(t); c.Check == nil || c.Check.Status != enum.FindingCheckChecking {
		t.Fatalf("after the merge: check %+v", c.Check)
	}
	d := e.everyRunListed(t, c.ID)
	seen := false
	for _, ev := range d.Timeline {
		seen = seen || ev.Text == "saw the change on main"
	}
	if !seen {
		t.Errorf("the timeline doesn't say the change was seen on main: %+v", d.Timeline)
	}
}

// A merge a fetch can't show, such as a squash, is a person's word; and a pushed branch is the end
// of its task once nothing waits for the merge any more: the finding is gone, or the case ended.
func TestPushedBranchWithoutSeeingTheMerge(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Round cents", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	cs := e.pushed(t, wi, strings.Repeat("cd", 20))
	if c := e.only(t); c.State != "ci" || c.Summary != "Pushed, waits for a merge into main" {
		t.Fatalf("pushed: state %s, summary %q", c.State, c.Summary)
	}
	// A case that ended before keeps its end: the push was its end then.
	if _, err := e.pool.Exec(ctx, `UPDATE cases SET status = 'done', ended_at = now() WHERE id = $1`, wi.CaseID); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.State != "done" || c.Tickets[0].Status != "Pushed" {
		t.Fatalf("an ended case: state %s, %q", c.State, c.Tickets[0].Status)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != enum.CaseDone {
		t.Fatalf("settling opened an ended case again: %s", c.Status)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE cases SET status = 'open', ended_at = NULL WHERE id = $1`, wi.CaseID); err != nil {
		t.Fatal(err)
	}

	// Squashed on the server: Lena says so, and the case can end.
	got, err := e.runs.Engineer.MarkMerged(ctx, e.user, wi.ID)
	if err != nil || got.ChangeSet == nil || got.ChangeSet.ID != cs || got.ChangeSet.MergedAt == nil {
		t.Fatalf("marked merged = %+v, %v", got.ChangeSet, err)
	}
	if _, err := e.runs.Engineer.MarkMerged(ctx, e.user, wi.ID); err == nil {
		t.Error("marked merged twice")
	}
	if c := e.only(t); c.State != "done" || c.Tickets[0].Status != "Merged into main" {
		t.Fatalf("after her word: state %s, %q", c.State, c.Tickets[0].Status)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if c := e.only(t); c.Status != enum.CaseDone {
		t.Errorf("the case didn't end: %s", c.Status)
	}
}

// Where a person opens the pull requests, a pushed change waits for one of them to do that
// (D124): a decision of its own, until GitHub tells of the pull request or the branch is merged
// without one.
func TestPushedChangeWaitsForItsPullRequest(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Round cents", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	cs := e.pushed(t, wi, strings.Repeat("ef", 20))
	form := "https://github.example.com/example-org/billing-api/compare/main...zunft/fix?quick_pull=1"
	var item uuid.UUID
	if err := e.pool.QueryRow(ctx, `UPDATE outbox_items SET open_pull_url = $2 WHERE change_set_id = $1 RETURNING id`, cs, form).Scan(&item); err != nil {
		t.Fatal(err)
	}
	c := e.only(t)
	if tk := c.Tickets[0]; tk.Stage != "ship" || tk.State != "you" || tk.Status != "Pushed: open the pull request" || tk.Outbox == nil || tk.Outbox.OpenPullURL != form {
		t.Fatalf("pushed: %s, %s, %q, %+v", tk.Stage, tk.State, tk.Status, tk.Outbox)
	}
	if len(c.Gates) != 1 || c.Gates[0].Kind != "pull" || c.Gates[0].ID != item || *c.Gates[0].TicketID != wi.ID || c.Gates[0].Title != "Open the pull request in "+e.repo.Name {
		t.Fatalf("gates: %+v", c.Gates)
	}
	if c.State != "you" || c.Column != "ship" {
		t.Fatalf("the case: state %s, column %s", c.State, c.Column)
	}

	// Someone opened it: the task has its pull request, and nothing waits for a person.
	if _, err := e.pool.Exec(ctx, `INSERT INTO pull_requests (repo_id, number, url, title, head_branch, base_branch, head_sha, state, author, work_item_id)
		VALUES ($1, 7, 'https://github.example.com/example-org/billing-api/pull/7', 'Round cents', 'zunft/fix', 'main', $2, 'open', 'lena', $3)`,
		e.repo.ID, strings.Repeat("ef", 20), wi.ID); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if tk := c.Tickets[0]; tk.State != "ci" || tk.Status != "#7 waits for CI" || len(c.Gates) != 0 {
		t.Fatalf("with its pull request: %s, %q, gates %+v", tk.State, tk.Status, c.Gates)
	}

	// CI failed on its head. Once the pull request has a new commit, that says nothing about it
	// any more: the task waits for CI again, however long the new commit's checks take (D126).
	if _, err := e.pool.Exec(ctx, `INSERT INTO pull_request_checks (pull_request_id, head_sha, status)
		SELECT id, head_sha, 'failed' FROM pull_requests WHERE work_item_id = $1`, wi.ID); err != nil {
		t.Fatal(err)
	}
	if tk := e.only(t).Tickets[0]; tk.State != "failed" || tk.Status != "Checks failed on #7" {
		t.Fatalf("after CI failed: %s, %q", tk.State, tk.Status)
	}
	// The check is run again and passes, and what is left is a status that waits for a review:
	// the task says what it waits for, by name (D127).
	for pending, want := range map[string]string{
		"{tide}":                            "#7 waits for tide",
		"{ci/e2e,tide}":                     "#7 waits for ci/e2e and tide",
		"{ci/e2e,ci/lint,tide,license/cla}": "#7 waits for ci/e2e, ci/lint and 2 more checks",
	} {
		if _, err := e.pool.Exec(ctx, `UPDATE pull_request_checks SET status = 'pending', pending = $2::text[]
			WHERE pull_request_id = (SELECT id FROM pull_requests WHERE work_item_id = $1)`, wi.ID, pending); err != nil {
			t.Fatal(err)
		}
		if tk := e.only(t).Tickets[0]; tk.State != "ci" || tk.Status != want {
			t.Fatalf("with %s pending: %s, %q", pending, tk.State, tk.Status)
		}
	}
	// A fix that was started and stopped, because the checks didn't fail any more, leaves the
	// task where its pull request is.
	fix, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Cancel(ctx, e.user, fix.ID); err != nil {
		t.Fatal(err)
	}
	if tk := e.only(t).Tickets[0]; tk.Stage != "ship" || tk.State != "ci" || !strings.HasPrefix(tk.Status, "#7 waits for ") {
		t.Fatalf("after its fix was stopped: %s, %s, %q", tk.Stage, tk.State, tk.Status)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM runs WHERE id = $1`, fix.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE pull_request_checks SET status = 'failed', pending = '{}'
		WHERE pull_request_id = (SELECT id FROM pull_requests WHERE work_item_id = $1)`, wi.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE pull_requests SET head_sha = $2 WHERE work_item_id = $1`, wi.ID, strings.Repeat("12", 20)); err != nil {
		t.Fatal(err)
	}
	if tk := e.only(t).Tickets[0]; tk.State != "ci" || tk.Status != "#7 waits for CI" {
		t.Fatalf("after a new commit: %s, %q", tk.State, tk.Status)
	}

	// Merged without a pull request: that ends the wait as well.
	if _, err := e.pool.Exec(ctx, `DELETE FROM pull_requests WHERE work_item_id = $1`, wi.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.MarkMerged(ctx, e.user, wi.ID); err != nil {
		t.Fatal(err)
	}
	c = e.only(t)
	if tk := c.Tickets[0]; tk.State != "done" || tk.Status != "Merged into main" || len(c.Gates) != 0 {
		t.Fatalf("merged without one: %s, %q, gates %+v", tk.State, tk.Status, c.Gates)
	}
}

// asks records a dependency request of the run that waits for a person.
func (e env) asks(t *testing.T, run uuid.UUID, command string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO dependency_requests (run_id, repo_id, command, paths, status)
		SELECT id, repo_id, $2, '{go.mod}', 'waiting' FROM runs WHERE id = $1 RETURNING id`, run, command).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// ran records a run that Zunft started on its own, of a role, on a review request if one is given.
func (e env) ran(t *testing.T, role string, review *uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO runs (role, status, repo_id, review_request_id, token_budget, backend, harness, time_limit_seconds, deadline)
		VALUES ($1, 'succeeded', $2, $3, 1000, 'process', 'opencode', 3600, now()) RETURNING id`, role, e.repo.ID, review).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Every dependency request that waits for a person is listed in one place (D125): as a decision
// of the open case its run belongs to, whichever part of the case the run works on, and on its
// own when the run belongs to no case or its case ended. One that was counted for people but
// listed nowhere could not be decided.
func TestWaitingDependenciesAreListedOnce(t *testing.T) {
	e := setup(t)
	ctx := t.Context()

	// A case the Architect plans, a ticket, a review, and a finding's case the Auditor checks again.
	d, err := e.runs.Architect.CreateDesign(ctx, e.user, architect.DesignCreate{RepoID: e.repo.ID, Title: "Verify webhook signatures"})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Cache exchange rates", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	rr, err := e.runs.QA.CreateReviewRequest(ctx, e.user, qa.ReviewRequestInput{RepoID: e.repo.ID, Title: "Retry failed payouts", Base: "main", Head: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.findings.Report(ctx, []string{"auditor:security"}, &e.repo.ID, []findings.Result{{
		Detector: "auditor:security", Fingerprint: "webhooks", Domain: "code", Severity: "high",
		Title: "Webhooks are accepted unsigned", Explanation: "The handler never checks X-Signature.",
		Evidence: []findings.Evidence{{Label: "the handler", Path: "internal/webhooks/handler.go", Line: 42, Snippet: "body, _ := io.ReadAll(r.Body)"}},
	}}); err != nil {
		t.Fatal(err)
	}
	open, err := e.findings.OpenInRepo(ctx, e.repo.ID)
	if err != nil || len(open) != 1 {
		t.Fatalf("findings = %v, %v", open, err)
	}
	fixed, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Check the signature", Finding: &open[0].ID, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.runs.Runs.Start(ctx, fixed.LatestRun.ID)
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "It's verified already."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.cases.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	checked, err := e.cases.Get(ctx, fixed.CaseID)
	if err != nil || checked.Check == nil || checked.Check.Run == nil {
		t.Fatalf("the finding's case has no check: %+v, %v", checked.Check, err)
	}
	// A ticket whose case someone closed, and the Indexer, whose runs belong to no case.
	dropped, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Drop the old exporter", Start: true})
	if err != nil {
		t.Fatal(err)
	}

	type want struct {
		c     uuid.UUID // the case that lists it; none: Work lists it on its own
		stage pipeline.Stage
	}
	wants := map[uuid.UUID]want{
		e.asks(t, d.LatestRun.ID, "go mod download -x"):          {d.CaseID, "design"},
		e.asks(t, wi.LatestRun.ID, "go mod vendor"):              {wi.CaseID, "implement"},
		e.asks(t, e.ran(t, "qa", &rr.ID), "go test -run xxx ./"): {rr.CaseID, "review"},
		e.asks(t, checked.Check.Run.ID, "go build ./..."):        {fixed.CaseID, "verify"},
		e.asks(t, dropped.LatestRun.ID, "go get ./..."):          {},
		e.asks(t, e.ran(t, "indexer", nil), "go list -m all"):    {},
		e.asks(t, e.ran(t, "auditor", nil), "go vet ./..."):      {},
	}
	if _, err := e.cases.Close(ctx, e.user, dropped.CaseID, "Not needed any more."); err != nil {
		t.Fatal(err)
	}

	// What Work shows: the decisions of the open cases, and the requests without one.
	all, err := e.cases.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type place struct {
		c     uuid.UUID
		stage pipeline.Stage
	}
	listed := map[uuid.UUID][]place{}
	for _, c := range all {
		for _, g := range c.Gates {
			if c.Status == enum.CaseOpen && g.Kind == "dependencies" {
				listed[g.ID] = append(listed[g.ID], place{c.ID, g.Stage})
			}
		}
	}
	waiting, err := e.runs.Dependencies.WaitingDependencyRequests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.runs.Dependencies.CountWaitingDependencyRequests(ctx); err != nil || n != len(wants) || len(waiting) != len(wants) {
		t.Fatalf("%d requests counted, %d listed, want %d (%v)", n, len(waiting), len(wants), err)
	}
	for _, r := range waiting {
		w, in := wants[r.ID], listed[r.ID]
		switch {
		case w.c == uuid.Nil:
			if r.CaseID != nil || len(in) != 0 {
				t.Errorf("%q belongs on its own: case %v, listed in %+v", r.Command, r.CaseID, in)
			}
		case r.CaseID == nil || *r.CaseID != w.c || len(in) != 1 || in[0] != (place{w.c, w.stage}):
			t.Errorf("%q belongs in case %s at %s: case %v, listed in %+v", r.Command, w.c, w.stage, r.CaseID, in)
		}
	}
	// The closed case's page still shows what waited in it.
	if c, err := e.cases.Get(ctx, dropped.CaseID); err != nil || len(c.Gates) != 1 || c.Gates[0].Kind != "dependencies" {
		t.Errorf("the closed case's decisions: %+v, %v", c.Gates, err)
	}
	// What the Architect and the Auditor asked for doesn't move their cases: their runs went on.
	// The case waits for a person all the same, and says so itself: no page has to work that out.
	if c, err := e.cases.Get(ctx, d.CaseID); err != nil || c.Column != "design" || c.State != "you" || stage(c, "design").State != "pending" || c.Summary != "Approve dependencies: go mod download -x" {
		t.Errorf("the design's case: column %s, state %s, summary %q, %v", c.Column, c.State, c.Summary, err)
	}
}

// A decision waits in its case however many decisions wait elsewhere: the cases read every one,
// and not the newest of them.
func TestEveryPendingDecisionIsShown(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	alone := agents.New(e.pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{runs.RoleEngineer}}, Engineer: engineer.Config{Timeout: time.Hour}}, queue{}, slog.Default())
	ob := outbox.New(e.pool, alone, queue{}, nil, slog.Default())
	wi, err := alone.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Read GREETING", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	e.readyChange(t, alone, ob, wi)
	// 250 newer decisions that belong to no task.
	if _, err := e.pool.Exec(ctx, `INSERT INTO outbox_items (kind, status, title, target, created_at)
		SELECT 'push_change_set', 'pending', 'Another push', 'x', now() + n * interval '1 second' FROM generate_series(1, 250) n`); err != nil {
		t.Fatal(err)
	}
	c, err := e.cases.Get(ctx, wi.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	if tk := c.Tickets[0]; len(c.Gates) != 1 || c.Gates[0].Kind != "ack" || c.State != "you" || tk.State != "you" || tk.Status != "The change waits for your ack" {
		t.Fatalf("the oldest of 251 decisions: gates %+v, case %s, task %s %q", c.Gates, c.State, tk.State, tk.Status)
	}
}

// A case Zunft can't read doesn't take the others off Work, and doesn't keep them from being
// settled: it is listed and says that something is wrong with it.
func TestOneUnreadableCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	fine, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Nothing to do", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(ctx, fine.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Already done."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	// Another case, whose task has a pull request, and a database that can't say what CI said
	// about it: that case can't be read.
	broken, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.other.ID, Title: "Round cents"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO pull_requests (repo_id, number, url, title, head_branch, base_branch, head_sha, state, author, work_item_id)
		VALUES ($1, 7, 'https://github.example.com/example-org/platform-gitops/pull/7', 'Round cents', 'zunft/fix', 'main', $2, 'open', 'lena', $3)`,
		e.other.ID, strings.Repeat("ef", 20), broken.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `ALTER TABLE pull_request_checks RENAME TO pull_request_checks_gone`); err != nil {
		t.Fatal(err)
	}
	all, err := e.cases.List(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("the list with a case that can't be read: %d cases, %v", len(all), err)
	}
	for _, c := range all {
		switch c.ID {
		case fine.CaseID:
			if c.State != "done" || c.Summary != "No change needed" {
				t.Errorf("the other case: %s, %q", c.State, c.Summary)
			}
		case broken.CaseID:
			if c.State != "failed" || c.Title != "Round cents" || !strings.Contains(c.Summary, "couldn't read this case") {
				t.Errorf("the case that can't be read: %s, %q, %q", c.State, c.Title, c.Summary)
			}
		}
	}
	// Settling reports the case it couldn't settle, and has settled the other.
	if err := e.cases.Settle(ctx); err == nil || !strings.Contains(err.Error(), broken.CaseID.String()) {
		t.Fatalf("settling with a case that can't be read: %v", err)
	}
	var stored enum.CaseStatus
	if err := e.pool.QueryRow(ctx, "SELECT status FROM cases WHERE id = $1", fine.CaseID).Scan(&stored); err != nil || stored != enum.CaseDone {
		t.Fatalf("the other case after settling: %s, %v", stored, err)
	}
}
