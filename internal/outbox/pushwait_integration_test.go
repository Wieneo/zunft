package outbox_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// changeFor runs the Engineer once on a ticket: a commit on its branch, uploaded and checked.
func (e *env) changeFor(t *testing.T, wi engineer.WorkItem, file string) engineer.ChangeSet {
	t.Helper()
	run, err := e.svc.Engineer.StartEngineer(t.Context(), e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ = e.svc.Runs.Start(t.Context(), run.ID)
	if _, err := e.svc.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Added " + file}); err != nil {
		t.Fatal(err)
	}
	branch := engineer.BranchName(wi.ID, wi.Title)
	work := filepath.Join(t.TempDir(), "work")
	git(t, "", "clone", "-q", e.remote, work)
	git(t, work, "checkout", "-q", "-b", branch)
	if err := os.WriteFile(filepath.Join(work, file), []byte("package stats\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-q", "-m", "add "+file)
	bundle := filepath.Join(t.TempDir(), "b.bundle")
	git(t, work, "bundle", "create", "-q", bundle, "main.."+branch)
	b, _ := os.ReadFile(bundle)
	cs, err := e.svc.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{
		Branch: branch, BaseSHA: git(t, work, "rev-parse", "main"), HeadSHA: git(t, work, "rev-parse", branch), Bundle: b,
	})
	if err != nil {
		t.Fatal(err)
	}
	cs, err = e.svc.Engineer.FinishCheck(t.Context(), cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, "")
	if err != nil || cs.Status != enum.ChangeSetReady {
		t.Fatalf("check: %+v, %v", cs, err)
	}
	if _, err := e.svc.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	return cs
}

// startTask adds a task to the case and starts its Engineer run: the task is at work.
func (e *env) startTask(t *testing.T, title string, caseID uuid.UUID) (engineer.WorkItem, runs.Run) {
	t.Helper()
	wi, err := e.svc.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{
		RepoID: e.wi.Repo.ID, Title: title, Start: true, Case: &caseID,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	return wi, run
}

// A case's pushes are proposed together once all its tasks are done: a ready change of a case
// whose other task is still at work gets no outbox item, from ProposeChangeSet,
// ProposeCaseChanges or the backstop; a failed task holds it; a task that needed no change
// finishes the case and both pushes are proposed together, once only; a task added meanwhile is
// waited for. A change whose own ticket has a pull request open (D98, D127) is the exception:
// see TestOpenPullProposesDespiteTheCase.
func TestPushWaitsForTheCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	// A case with two tasks: the first is the setup's, the second joins it.
	one := e.wi
	two, twoRun := e.startTask(t, "Set the version", one.CaseID)

	// The first change is checked and ready while the second task is still at work: no push is
	// proposed, by any trigger.
	cs1 := e.changeFor(t, one, "median.go")
	if it, err := e.outbox.ForChangeSet(ctx, cs1.ID); err != nil || it != nil {
		t.Fatalf("the first change has an item %+v, %v; want none while the other task works", it, err)
	}
	if it, err := e.outbox.ProposeChangeSet(ctx, cs1); err != nil || it.ID != uuid.Nil {
		t.Fatalf("propose while the other task works = %+v, %v; want nothing", it, err)
	}
	if err := e.outbox.ProposeCaseChanges(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.ProposeWaitingChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.outbox.CountPending(ctx); n != 0 {
		t.Fatalf("pending = %d; want none", n)
	}

	// The second task fails: the first change keeps waiting, for someone to run it again.
	if _, err := e.svc.Runs.Finish(ctx, twoRun.ID, enum.RunFailed, "the agent didn't submit its result"); err != nil {
		t.Fatal(err)
	}
	if it, err := e.outbox.ProposeChangeSet(ctx, cs1); err != nil || it.ID != uuid.Nil {
		t.Fatalf("propose after a task failed = %+v, %v; want nothing", it, err)
	}
	if n, _ := e.outbox.CountPending(ctx); n != 0 {
		t.Fatalf("pending = %d after a task failed", n)
	}

	// Meanwhile a third task joins the case. No push has been proposed, so it is waited for too.
	_, threeRun := e.startTask(t, "Document GREETING", one.CaseID)

	// The second task again: its change is checked and ready, and still the third is at work.
	cs2 := e.changeFor(t, two, "chart.go")
	if it, err := e.outbox.ProposeChangeSet(ctx, cs2); err != nil || it.ID != uuid.Nil {
		t.Fatalf("the second change proposed while the third task works: %+v, %v", it, err)
	}
	if n, _ := e.outbox.CountPending(ctx); n != 0 {
		t.Fatalf("pending = %d; want none while the third task works", n)
	}

	// The third task needs no change. That finishes it, and with it the case's work: both
	// pushes are proposed together, once only.
	if _, err := e.svc.Engineer.SubmitResult(ctx, threeRun, engineer.ResultInput{Summary: "The README says it already."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Engineer.UploadChangeSet(ctx, threeRun, engineer.Upload{Branch: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.Finish(ctx, threeRun.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.ProposeCaseChanges(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]uuid.UUID{"first": cs1.ID, "second": cs2.ID} {
		if it, err := e.outbox.ForChangeSet(ctx, id); err != nil || it == nil {
			t.Errorf("the %s change has no item: %+v, %v", name, it, err)
		}
	}
	if n, _ := e.outbox.CountPending(ctx); n != 2 {
		t.Fatalf("pending = %d, want both pushes", n)
	}
	// Once only: asking again, by any trigger, proposes nothing more.
	if err := e.outbox.ProposeCaseChanges(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.ProposeWaitingChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.outbox.CountPending(ctx); n != 2 {
		t.Errorf("asked again: pending = %d, want 2", n)
	}
}

// A follow-up fix on a ticket whose pull request is open proposes even while the case's other
// tasks are still at work (D98, D127): its change was pushed before.
func TestOpenPullProposesDespiteTheCase(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	one := e.wi
	// The ticket's change was pushed before: its pull request is open.
	if _, err := e.pool.Exec(ctx, `INSERT INTO pull_requests (repo_id, number, url, title, head_branch, base_branch, head_sha, state, author, work_item_id)
		SELECT $1, 1, 'https://github.example.com/example-org/billing-api/pull/1', title, 'zunft/fix', 'main', '', 'open', 'lena', $2
		FROM work_items WHERE id = $2`,
		one.Repo.ID, one.ID); err != nil {
		t.Fatal(err)
	}
	// Another task is at work: it would hold a normal change back.
	_, twoRun := e.startTask(t, "Set the version", one.CaseID)

	// The follow-up fix's change is ready: it proposes despite the waiting case.
	cs := e.changeFor(t, one, "fix.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil || it.ID == uuid.Nil || it.Status != enum.OutboxPending {
		t.Fatalf("propose a follow-up fix while the case waits = %+v, %v", it, err)
	}
	if _, err := e.svc.Runs.Finish(ctx, twoRun.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
}

// The same exception holds on the paths production runs: ProposeCaseChanges (what the check
// worker and moveReviewed call) and the backstop propose a follow-up fix whose case's other
// tasks are still at work, so an open pull doesn't wait for its case (D98, D127).
func TestOpenPullProposesThroughTheWorkerPath(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	one := e.wi
	// The ticket's change was pushed before: its pull request is open.
	if _, err := e.pool.Exec(ctx, `INSERT INTO pull_requests (repo_id, number, url, title, head_branch, base_branch, head_sha, state, author, work_item_id)
		SELECT $1, 1, 'https://github.example.com/example-org/billing-api/pull/1', title, 'zunft/fix', 'main', '', 'open', 'lena', $2
		FROM work_items WHERE id = $2`,
		one.Repo.ID, one.ID); err != nil {
		t.Fatal(err)
	}
	// Another task is at work: it would hold a normal change back.
	_, twoRun := e.startTask(t, "Set the version", one.CaseID)

	// The worker's path proposes the follow-up fix despite the waiting case.
	first := e.changeFor(t, one, "fix.go")
	if err := e.outbox.ProposeCaseChanges(ctx, one.ID); err != nil {
		t.Fatal(err)
	}
	if it, err := e.outbox.ForChangeSet(ctx, first.ID); err != nil || it == nil || it.Status != enum.OutboxPending {
		t.Fatalf("the worker path proposed no item: %+v, %v", it, err)
	}
	// The backstop proposes a later fix of the ticket the same way.
	second := e.changeFor(t, one, "fix2.go")
	if err := e.outbox.ProposeWaitingChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if it, err := e.outbox.ForChangeSet(ctx, second.ID); err != nil || it == nil || it.Status != enum.OutboxPending {
		t.Fatalf("the backstop proposed no item: %+v, %v", it, err)
	}
	if n, _ := e.outbox.CountPending(ctx); n != 1 {
		t.Errorf("pending = %d; a later fix supersedes the older proposal", n)
	}
	if _, err := e.svc.Runs.Finish(ctx, twoRun.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
}
