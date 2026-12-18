package engineer_test

import (
	"testing"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// task adds a task to a case and starts its Engineer run.
func (e *env) task(t *testing.T, title string, caseID uuid.UUID) (engineer.WorkItem, runs.Run) {
	t.Helper()
	wi, err := e.Engineer.CreateWorkItem(t.Context(), e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: title, Start: true, Case: &caseID})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	return wi, run
}

// qaOf is QA's run on a change set: nil while QA hasn't started on it.
func (e *env) qaOf(t *testing.T, id uuid.UUID) *engineer.ChangeSetQA {
	t.Helper()
	cs, err := e.Engineer.ChangeSet(t.Context(), id)
	if err != nil || cs.Status != enum.ChangeSetReviewing {
		t.Fatalf("change set = %s, %v; want it in review", cs.Status, err)
	}
	return cs.QA
}

// QA starts on a case's changes together (D113): a checked change waits until no task of its
// case is still being implemented. A task that failed holds the others back until it is run
// again; one that needed no change counts as finished; and a task added meanwhile is waited for
// too, since no review has started yet.
func TestQAWaitsForTheCase(t *testing.T) {
	e := setupWith(t, 1_000_000, func(c *agents.Config) { c.Engineer.QABeforeAck = true })
	ctx := t.Context()
	// A case with two tasks: the service, and the chart that deploys it.
	first := e.EngineerRun(t, "Read GREETING in the service")
	one, err := e.Engineer.WorkItem(ctx, *first.WorkItemID)
	if err != nil {
		t.Fatal(err)
	}
	two, second := e.task(t, "Set GREETING in the chart", one.CaseID)

	// The first change is checked while the second task is still at work: QA doesn't start.
	cs1 := e.change(t, first, "The service reads GREETING.")
	if cs1.Status != enum.ChangeSetReviewing || cs1.QA != nil {
		t.Fatalf("the first change = %s, QA %+v; want it to wait for the other task", cs1.Status, cs1.QA)
	}
	if n, err := e.Engineer.StartWaitingReviews(ctx); err != nil || n != 0 {
		t.Fatalf("the backstop started %d reviews, %v", n, err)
	}
	// Nor is a change nobody reviewed yet moved on to the ack.
	if moved, err := e.Engineer.MoveReviewedChangeSet(ctx, cs1.ID); err != nil || moved != nil {
		t.Fatalf("a waiting change was moved on: %+v, %v", moved, err)
	}

	// The second task fails: the first change keeps waiting, for someone to run it again.
	if _, err := e.Runs.Finish(ctx, second.ID, enum.RunFailed, "the agent didn't submit its result"); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Engineer.StartWaitingReviews(ctx); err != nil || n != 0 || e.qaOf(t, cs1.ID) != nil {
		t.Fatalf("after a task failed: %d reviews started, %v", n, err)
	}
	// Meanwhile a third task joins the case. No review has started, so it is waited for too.
	_, third := e.task(t, "Document GREETING", one.CaseID)

	// The second task again: its change is checked, and still the third is at work.
	if _, err := e.Engineer.StartEngineer(ctx, e.User, two.ID); err != nil {
		t.Fatal(err)
	}
	again, _, err := e.Runs.Start(ctx, e.latestRun(t, two.ID).ID)
	if err != nil {
		t.Fatal(err)
	}
	cs2 := e.change(t, again, "The chart sets GREETING.")
	if cs2.QA != nil || e.qaOf(t, cs1.ID) != nil {
		t.Fatalf("reviews started while a task was still at work: %+v, %+v", cs2.QA, e.qaOf(t, cs1.ID))
	}

	// The third task needs no change. That finishes it, and with it the case's implementing: QA
	// is queued on both changes.
	if _, err := e.Engineer.SubmitResult(ctx, third, engineer.ResultInput{Summary: "The README says it already."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Engineer.UploadChangeSet(ctx, third, engineer.Upload{Branch: e.branchOf(t, third)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(ctx, third.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]uuid.UUID{"first": cs1.ID, "second": cs2.ID} {
		if q := e.qaOf(t, id); q == nil || q.RunStatus != enum.RunQueued {
			t.Errorf("the %s change: QA %+v; want it queued now", name, q)
		}
	}
	// Once only: asking again starts nothing more.
	if n, err := e.Engineer.StartReviews(ctx, one.CaseID); err != nil || n != 0 {
		t.Errorf("asked again: %d more reviews, %v", n, err)
	}

	// A task added now doesn't stop the reviews that started; its own change is reviewed when it
	// is checked, as nothing else is being implemented then.
	_, fourth := e.task(t, "Mention GREETING in the changelog", one.CaseID)
	if q := e.qaOf(t, cs1.ID); q == nil || q.RunStatus != enum.RunQueued {
		t.Errorf("a later task took back a review that had started: %+v", q)
	}
	if cs4 := e.change(t, fourth, "Changelog entry."); cs4.QA == nil {
		t.Error("the later task's change wasn't reviewed once it was the only one left")
	}
}
