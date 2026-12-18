package engineer_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// change submits, uploads and checks an Engineer run's change; it returns the change set, in
// review by QA.
func (e *env) change(t *testing.T, run runs.Run, summary string) engineer.ChangeSet {
	t.Helper()
	cs, err := e.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: summary})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{
		Branch: e.branchOf(t, run), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	cs, err = e.Engineer.FinishCheck(t.Context(), cs.ID, []engineer.Check{{Name: "No secrets", OK: true, Detail: "gitleaks found nothing."}}, []engineer.File{{Path: "stats/median.go", Added: 12}}, "diff\n")
	if err != nil {
		t.Fatal(err)
	}
	if cs, err = e.Engineer.ChangeSet(t.Context(), cs.ID); err != nil {
		t.Fatal(err)
	}
	return cs
}

// review runs QA on a change set in review and submits its verdict, or none.
func (e *env) review(t *testing.T, cs engineer.ChangeSet, verdict string) runs.Briefing {
	t.Helper()
	if cs.Status != enum.ChangeSetReviewing || cs.QA == nil || cs.QA.RunStatus != enum.RunQueued {
		t.Fatalf("change set = %s, QA %+v: want it in review, QA queued", cs.Status, cs.QA)
	}
	qaRun, _, err := e.Runs.Start(t.Context(), cs.QA.RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(t.Context(), qaRun)
	if err != nil {
		t.Fatal(err)
	}
	status := enum.RunFailed
	if verdict != "" {
		if _, err := e.QA.SubmitReview(t.Context(), qaRun, qa.ReviewInput{
			Verdict: verdict, Summary: "Median sorts the caller's slice.",
			Comments: []qa.Comment{{Path: "stats/median.go", Line: 7, Severity: "major", Body: "Sort a copy, not the input."}},
		}); err != nil {
			t.Fatal(err)
		}
		status = enum.RunSucceeded
	}
	if _, err := e.Runs.Finish(t.Context(), qaRun.ID, status, ""); err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *env) latestRun(t *testing.T, workItem uuid.UUID) runs.Run {
	t.Helper()
	wi, err := e.Engineer.WorkItem(t.Context(), workItem)
	if err != nil || wi.LatestRun == nil {
		t.Fatalf("ticket = %+v, %v", wi, err)
	}
	return *wi.LatestRun
}

// QA reviews the Engineer's change before the ack; its requests for changes go back to the
// Engineer twice at most, then the change waits for the ack with QA's review (D102).
func TestQABeforeAck(t *testing.T) {
	e := setupWith(t, 1_000_000, func(c *agents.Config) { c.Engineer.QABeforeAck = true })
	run := e.EngineerRun(t, "Add Median")
	cs := e.change(t, run, "Added Median with tests.")

	b := e.review(t, cs, "request_changes")
	if !b.Continue || b.Base != strings.Repeat("a", 40) || b.Head != b.Base || b.Branch != "" {
		t.Errorf("QA's briefing: continue %v, base %s, head %s, branch %q: want the change put on its base", b.Continue, b.Base, b.Head, b.Branch)
	}
	for _, want := range []string{"Add Median", "Added Median with tests.", "No secrets: passed", "round 1 of at most 3", strings.Repeat("b", 40)} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("QA's prompt lacks %q", want)
		}
	}
	if strings.Contains(b.Prompt, "Your review of the last version") {
		t.Error("the first round has no earlier review")
	}
	ready, err := e.Engineer.MoveReviewedChangeSet(t.Context(), cs.ID)
	if err != nil || ready != nil {
		t.Fatalf("after QA asked for changes: %+v, %v; want the Engineer to revise it", ready, err)
	}
	if got, _ := e.Engineer.ChangeSet(t.Context(), cs.ID); got.Status != enum.ChangeSetRevised || got.QA.Review == nil || got.QA.Review.Verdict != "request_changes" {
		t.Errorf("change set = %s, QA %+v", got.Status, got.QA)
	}

	// Round 2: a new Engineer run revises the change, told what QA asked for.
	rev := e.latestRun(t, cs.WorkItemID)
	if rev.ID == run.ID || rev.Role != "engineer" || rev.ContinuesRunID == nil || *rev.ContinuesRunID != run.ID || rev.Reason != enum.RunRevision {
		t.Fatalf("revising run = %+v", rev)
	}
	rev, _, err = e.Runs.Start(t.Context(), rev.ID)
	if err != nil {
		t.Fatal(err)
	}
	eb, err := e.Runs.Briefing(t.Context(), rev)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"asks for changes (round 1 of 2)", "`stats/median.go:7` (major): Sort a copy, not the input.", "Added Median with tests."} {
		if !strings.Contains(eb.Prompt, want) {
			t.Errorf("the Engineer's prompt lacks %q", want)
		}
	}
	if !eb.Continue {
		t.Error("the revising run must start from the change's commits")
	}
	cs2 := e.change(t, rev, "Added Median, sorting a copy.")
	if cs2.QARounds != 1 {
		t.Errorf("rounds = %d, want 1", cs2.QARounds)
	}
	b = e.review(t, cs2, "request_changes")
	if !strings.Contains(b.Prompt, "Your review of the last version") || !strings.Contains(b.Prompt, "Sort a copy, not the input.") {
		t.Error("QA's second round must see its first review")
	}
	if ready, err := e.Engineer.MoveReviewedChangeSet(t.Context(), cs2.ID); err != nil || ready != nil {
		t.Fatalf("round 2: %+v, %v", ready, err)
	}

	// Round 3: QA still asks for changes, and the change waits for the ack with its review.
	rev2, _, err := e.Runs.Start(t.Context(), e.latestRun(t, cs.WorkItemID).ID)
	if err != nil {
		t.Fatal(err)
	}
	cs3 := e.change(t, rev2, "Added Median; kept the sort, see the summary.")
	if cs3.QARounds != 2 {
		t.Errorf("rounds = %d, want 2", cs3.QARounds)
	}
	e.review(t, cs3, "request_changes")
	ready, err = e.Engineer.MoveReviewedChangeSet(t.Context(), cs3.ID)
	if err != nil || ready == nil || ready.Status != enum.ChangeSetReady || ready.ID != cs3.ID {
		t.Fatalf("after %d rounds: %+v, %v; want it ready for the ack", 2, ready, err)
	}
	if again, err := e.Engineer.MoveReviewedChangeSet(t.Context(), cs3.ID); err != nil || again != nil {
		t.Errorf("moving it twice: %+v, %v", again, err)
	}
	if r := e.latestRun(t, cs.WorkItemID); r.ID != rev2.ID {
		t.Errorf("a fourth Engineer run started: %+v", r)
	}
	runsOf, err := e.Engineer.WorkItemRuns(t.Context(), cs.WorkItemID)
	if err != nil || len(runsOf) != 6 {
		t.Errorf("the ticket's runs, QA's included: %d, %v; want 3 Engineer and 3 QA runs", len(runsOf), err)
	}
}

// QA approves: the change waits for the ack. A QA run that ends without a review is tried once
// more; when that fails too, the change waits for the ack without a review.
func TestQAApprovesOrFails(t *testing.T) {
	e := setupWith(t, 1_000_000, func(c *agents.Config) { c.Engineer.QABeforeAck = true })
	cs := e.change(t, e.EngineerRun(t, "Add Median"), "Added Median with tests.")
	e.review(t, cs, "approve")
	if ready, err := e.Engineer.MoveReviewedChangeSet(t.Context(), cs.ID); err != nil || ready == nil || ready.Status != enum.ChangeSetReady {
		t.Fatalf("approved: %+v, %v", ready, err)
	}

	cs = e.change(t, e.EngineerRun(t, "Add Mode"), "Added Mode.")
	first := cs.QA.RunID
	e.review(t, cs, "")
	if ready, err := e.Engineer.MoveReviewedChangeSet(t.Context(), cs.ID); err != nil || ready != nil {
		t.Fatalf("after a failed QA run: %+v, %v; want QA to try again", ready, err)
	}
	cs, _ = e.Engineer.ChangeSet(t.Context(), cs.ID)
	if cs.QA == nil || cs.QA.RunID == first {
		t.Fatalf("QA = %+v: want a second run", cs.QA)
	}
	if ids, err := e.Engineer.ReviewedChangeSets(t.Context()); err != nil || len(ids) != 0 {
		t.Errorf("reviewed while QA runs: %v, %v", ids, err)
	}
	e.review(t, cs, "")
	if ids, err := e.Engineer.ReviewedChangeSets(t.Context()); err != nil || len(ids) != 1 || ids[0] != cs.ID {
		t.Errorf("reviewed = %v, %v", ids, err)
	}
	if ready, err := e.Engineer.MoveReviewedChangeSet(t.Context(), cs.ID); err != nil || ready == nil || ready.Status != enum.ChangeSetReady {
		t.Fatalf("after two failed QA runs: %+v, %v; want it ready without a review", ready, err)
	}
}

// Without QA before the ack, a checked change is ready at once.
func TestNoQABeforeAck(t *testing.T) {
	e := setup(t, 1_000_000)
	cs := e.change(t, e.EngineerRun(t, "Add Median"), "Added Median with tests.")
	if cs.Status != enum.ChangeSetReady || cs.QA != nil {
		t.Errorf("change set = %s, QA %+v", cs.Status, cs.QA)
	}
}
