package pulls_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"zunft/internal/engineer"
	"zunft/internal/pulls"
)

// A CI system outside GitHub reports commit statuses, not check runs (D126). One that failed
// reaches the task like a failed check run, without a log, and the Engineer tries a fix. A
// status that stays pending, as a merge bot's does while it waits for a review, holds the
// failure back for a while only; while nothing failed, nothing is recorded with one pending.
func TestCommitStatusesAreChecks(t *testing.T) {
	const owner, name = "example-org", "payments-api"
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Show cents"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs := e.engineer(t, run, wi, "cents.go")
	if res := e.push(t, cs); !strings.Contains(res, "Opened draft pull request #1") {
		t.Fatalf("push: %s", res)
	}
	e.q.handled(t, e.svc)
	status := func(sha, context, state, description string) {
		t.Helper()
		if err := e.gh.SetStatus(owner, name, sha, context, state, description); err != nil {
			t.Fatal(err)
		}
		e.q.handled(t, e.svc)
	}
	stored := func() (n int) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM github_events WHERE event = 'status'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Checks that start say nothing yet: their events aren't even stored.
	status(cs.HeadSHA, "merge-bot", "pending", "Needs a review.")
	status(cs.HeadSHA, "ci/unit", "pending", "Job started.")
	status(cs.HeadSHA, "ci/lint", "pending", "Job started.")
	if n := stored(); n != 0 || len(e.q.checks) != 0 {
		t.Fatalf("pending statuses: %d stored, looks %v", n, e.q.checks)
	}

	// The linter passes: Zunft looks, and has nothing to record while others are pending.
	status(cs.HeadSHA, "ci/lint", "success", "Job succeeded.")
	if n := stored(); n != 1 {
		t.Fatalf("a finished status: %d stored", n)
	}
	if again := e.lookedAfter(t, time.Minute); again != pulls.LookAgainPending {
		t.Fatalf("with nothing failed and two pending: look again in %s", again)
	}
	// The tests fail: Zunft waits for the rest, for a while.
	status(cs.HeadSHA, "ci/unit", "failure", "Job failed.")
	if again := e.lookedAfter(t, time.Minute); again != pulls.LookAgain {
		t.Fatalf("with a failure and one pending: look again in %s", again)
	}
	w, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || w.PullRequest == nil || w.PullRequest.Checks != nil {
		t.Fatalf("recorded too early: %+v, %v", w.PullRequest, err)
	}
	// The merge bot's status doesn't come: the failure is recorded without it.
	if again, err := e.svc.Checks(ctx, w.PullRequest.ID, cs.HeadSHA, pulls.StatusPatience); err != nil || again != 0 {
		t.Fatalf("after waiting: look again in %s, %v", again, err)
	}
	w, _ = e.runs.Engineer.WorkItem(ctx, wi.ID)
	ck := w.PullRequest.Checks
	if ck == nil || ck.Status != "failed" || ck.HeadSHA != cs.HeadSHA || ck.RunID == nil || !slices.Equal(ck.Pending, []string{"merge-bot"}) {
		t.Fatalf("checks: %+v", ck)
	}
	if len(ck.Failures) != 1 {
		t.Fatalf("failures: %+v", ck.Failures)
	}
	if f := ck.Failures[0]; f.Name != "ci/unit" || f.Conclusion != "failure" || f.Summary != "Job failed." || f.Log != "" || f.URL == "" {
		t.Fatalf("the failure: %+v", f)
	}

	// The Engineer's run knows the check by its name and its line, and that it has no log.
	fix, err := e.runs.Runs.Run(ctx, *ck.RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.runs.Runs.Briefing(ctx, fix)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### ci/unit (failure)", "Job failed.", "No log came with it."} {
		if !strings.Contains(b.Prompt, want) {
			t.Fatalf("the briefing lacks %q:\n%s", want, b.Prompt)
		}
	}

	// The fix is pushed and its tests pass. The merge bot still waits, so the commit is pending
	// on GitHub and Zunft says nothing about it; the failure stays the earlier commit's.
	fixCS := e.engineer(t, fix, wi, "cents_fix.go")
	if res := e.push(t, fixCS); !strings.Contains(res, "Updated pull request #1") {
		t.Fatalf("pushing the fix: %s", res)
	}
	e.q.handled(t, e.svc)
	status(fixCS.HeadSHA, "merge-bot", "pending", "Needs a review.")
	status(fixCS.HeadSHA, "ci/unit", "success", "Job succeeded.")
	if again := e.lookedAfter(t, 2*pulls.StatusPatience); again != pulls.LookAgainPending {
		t.Fatalf("with nothing failed and one pending: look again in %s", again)
	}
	w, _ = e.runs.Engineer.WorkItem(ctx, wi.ID)
	if p := w.PullRequest; p.HeadSHA != fixCS.HeadSHA || p.Checks == nil || p.Checks.HeadSHA != cs.HeadSHA {
		t.Fatalf("after the fix: %+v", p)
	}
	// Someone reviews it, and the merge bot is content: the checks passed.
	status(fixCS.HeadSHA, "merge-bot", "success", "Ready to merge.")
	if e.looked(t) {
		t.Fatal("all statuses are in")
	}
	w, _ = e.runs.Engineer.WorkItem(ctx, wi.ID)
	if ck := w.PullRequest.Checks; ck.Status != "passed" || ck.HeadSHA != fixCS.HeadSHA || len(ck.Pending) != 0 || len(ck.Failures) != 0 {
		t.Fatalf("checks after the review: %+v", ck)
	}
}

// A check run is always waited for, also when a commit status failed meanwhile; and a status that
// errored failed.
func TestCheckRunsAndStatusesTogether(t *testing.T) {
	const owner, name = "example-org", "payments-api"
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Show cents"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs := e.engineer(t, run, wi, "cents.go")
	e.push(t, cs)
	e.q.handled(t, e.svc)

	e.gh.StartCheck(owner, name, cs.HeadSHA, "build")
	if err := e.gh.SetStatus(owner, name, cs.HeadSHA, "ci/deploy-preview", "error", "The runner is gone."); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if again := e.lookedAfter(t, 2*pulls.StatusPatience); again != pulls.LookAgain {
		t.Fatalf("a running check run: look again in %s", again)
	}
	if err := e.gh.FinishChecks(owner, name, cs.HeadSHA, map[string]string{"build": "", "test": "--- FAIL: TestCents"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if e.looked(t) {
		t.Fatal("all checks are done")
	}
	w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID)
	ck := w.PullRequest.Checks
	if ck == nil || ck.Status != "failed" || len(ck.Pending) != 0 || len(ck.Failures) != 2 {
		t.Fatalf("checks: %+v", ck)
	}
	if a, b := ck.Failures[0], ck.Failures[1]; a.Name != "test" || !strings.Contains(a.Log, "FAIL: TestCents") ||
		b.Name != "ci/deploy-preview" || b.Conclusion != "error" || b.Summary != "The runner is gone." || b.Log != "" {
		t.Fatalf("failures: %+v", ck.Failures)
	}
}
