package pulls_test

import (
	"slices"
	"strings"
	"testing"

	"zunft/internal/engineer"
	"zunft/internal/enum"
)

// A CI system outside GitHub reports commit statuses, not check runs (D126). One that failed
// reaches the task like a failed check run, without a log, and the Engineer tries a fix. Nothing
// waits for a status that is pending, as a merge bot's is while it waits for a review: the task
// names it (D127).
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

	// The linter passes: nothing failed so far, and the task names what is pending.
	status(cs.HeadSHA, "ci/lint", "success", "Job succeeded.")
	if n := stored(); n != 1 {
		t.Fatalf("a finished status: %d stored", n)
	}
	e.looked(t)
	if ck := e.checks(t, wi); ck == nil || ck.Status != enum.CheckPending || !slices.Equal(ck.Pending, []string{"merge-bot", "ci/unit"}) || len(ck.Failures) != 0 || ck.RunID != nil {
		t.Fatalf("with nothing failed and two pending: %+v", ck)
	}
	// The tests fail: that is a failure at once, whatever is still pending.
	status(cs.HeadSHA, "ci/unit", "failure", "Job failed.")
	e.looked(t)
	ck := e.checks(t, wi)
	if ck == nil || ck.Status != enum.CheckFailed || ck.HeadSHA != cs.HeadSHA || ck.RunID == nil || !slices.Equal(ck.Pending, []string{"merge-bot"}) {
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

	// The fix is pushed and its tests pass, while the merge bot still waits: nothing failed on
	// the new commit, and the task says what it waits for.
	fixCS := e.engineer(t, fix, wi, "cents_fix.go")
	if res := e.push(t, fixCS); !strings.Contains(res, "Updated pull request #1") {
		t.Fatalf("pushing the fix: %s", res)
	}
	e.q.handled(t, e.svc)
	status(fixCS.HeadSHA, "merge-bot", "pending", "Needs a review.")
	status(fixCS.HeadSHA, "ci/unit", "success", "Job succeeded.")
	e.looked(t)
	if ck := e.checks(t, wi); ck.Status != enum.CheckPending || ck.HeadSHA != fixCS.HeadSHA || !slices.Equal(ck.Pending, []string{"merge-bot"}) || len(ck.Failures) != 0 {
		t.Fatalf("after the fix: %+v", ck)
	}
	// Someone reviews it, and the merge bot is content: the checks passed.
	status(fixCS.HeadSHA, "merge-bot", "success", "Ready to merge.")
	e.looked(t)
	if ck := e.checks(t, wi); ck.Status != enum.CheckPassed || ck.HeadSHA != fixCS.HeadSHA || len(ck.Pending) != 0 || len(ck.Failures) != 0 {
		t.Fatalf("checks after the review: %+v", ck)
	}
}

// A check run is waited for, also when a commit status failed meanwhile: check runs end. And a
// status that errored failed.
func TestCheckRunsAndStatusesTogether(t *testing.T) {
	const owner, name = "example-org", "payments-api"
	e := setup(t)
	wi, cs := e.openPull(t, "Show cents")

	e.gh.StartCheck(owner, name, cs.HeadSHA, "build")
	if err := e.gh.SetStatus(owner, name, cs.HeadSHA, "ci/deploy-preview", "error", "The runner is gone."); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	if ck := e.checks(t, wi); ck != nil {
		t.Fatalf("with a check run still running: %+v", ck)
	}
	if err := e.gh.FinishChecks(owner, name, cs.HeadSHA, map[string]string{"build": "", "test": "--- FAIL: TestCents"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	ck := e.checks(t, wi)
	if ck == nil || ck.Status != enum.CheckFailed || len(ck.Pending) != 0 || len(ck.Failures) != 2 {
		t.Fatalf("checks: %+v", ck)
	}
	if a, b := ck.Failures[0], ck.Failures[1]; a.Name != "test" || !strings.Contains(a.Log, "FAIL: TestCents") ||
		b.Name != "ci/deploy-preview" || b.Conclusion != "error" || b.Summary != "The runner is gone." || b.Log != "" {
		t.Fatalf("failures: %+v", ck.Failures)
	}
}
