package pulls_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"zunft/internal/enum"
	"zunft/internal/pulls"
)

// What CI says about a commit changes, and Zunft keeps looking (D127). A check that is run again
// takes its failure off the task, and the Engineer's fix is stopped if its run hasn't ended;
// when it fails again, a new fix starts. A check that fails later is added, and a fix that
// hasn't started yet learns of it.
func TestFailureGoneStopsTheFix(t *testing.T) {
	const owner, name = "example-org", "payments-api"
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	status := func(context, state, description string) {
		t.Helper()
		if err := e.gh.SetStatus(owner, name, cs.HeadSHA, context, state, description); err != nil {
			t.Fatal(err)
		}
		e.q.handled(t, e.svc)
	}

	status("ci/unit", "failure", "Job failed.")
	e.looked(t)
	ck := e.checks(t, wi)
	if ck == nil || ck.Status != enum.CheckFailed || ck.RunID == nil {
		t.Fatalf("checks: %+v", ck)
	}
	first := *ck.RunID

	// Someone has the job run again. GitHub's event for a status that turns pending isn't
	// stored, so it is the sweep that finds out.
	status("ci/unit", "pending", "Job started.")
	if len(e.q.checks) != 0 {
		t.Fatalf("a pending status started a look: %v", e.q.checks)
	}
	if n := e.swept(t, time.Now().Add(4*time.Minute)); n != 1 {
		t.Fatalf("pull requests due: %d", n)
	}
	ck = e.checks(t, wi)
	if ck.Status != enum.CheckPending || !slices.Equal(ck.Pending, []string{"ci/unit"}) || ck.RunID != nil || ck.Note != "" {
		t.Fatalf("while it runs again: %+v", ck)
	}
	if len(ck.Failures) != 1 || ck.Failures[0].Name != "ci/unit" {
		t.Fatalf("what failed before stays to be seen: %+v", ck.Failures)
	}
	if run, err := e.runs.Runs.Run(ctx, first); err != nil || run.Status != enum.RunCancelled || !strings.Contains(run.Error, "pull request #1 that it was to fix don't fail any more") {
		t.Fatalf("the fix's run: %+v, %v", run, err)
	}

	// It fails again: the Engineer tries anew.
	status("ci/unit", "failure", "Job failed.")
	e.looked(t)
	ck = e.checks(t, wi)
	if ck.Status != enum.CheckFailed || ck.RunID == nil || *ck.RunID == first {
		t.Fatalf("after it failed again: %+v", ck)
	}
	second := *ck.RunID

	// A slower job fails later: it is added, without a second run, and the run that hasn't
	// started yet is told of both.
	status("ci/e2e", "failure", "Job failed after 40 minutes.")
	e.looked(t)
	ck = e.checks(t, wi)
	if len(ck.Failures) != 2 || ck.Failures[0].Name != "ci/unit" || ck.Failures[1].Name != "ci/e2e" || ck.RunID == nil || *ck.RunID != second {
		t.Fatalf("after the late failure: %+v", ck)
	}
	run, err := e.runs.Runs.Run(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.runs.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### ci/unit (failure)", "### ci/e2e (failure)", "Job failed after 40 minutes."} {
		if !strings.Contains(b.Prompt, want) {
			t.Fatalf("the briefing lacks %q:\n%s", want, b.Prompt)
		}
	}
}

// A fix that is finished when its checks pass after all stays for a person to decide on, marked,
// and a person's approval on GitHub doesn't push it (D127, D98). Once the checks fail again, it
// does.
func TestFinishedFixWaitsWhenChecksPass(t *testing.T) {
	const owner, name = "example-org", "payments-api"
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	_, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if it.Status != enum.OutboxPending || it.ChecksFix == nil || it.ChecksFix.NoLongerFails {
		t.Fatalf("the fix: %+v, %+v", it, it.ChecksFix)
	}
	fixRun := *e.checks(t, wi).RunID

	// The job is run again and passes. Before Zunft has looked, Lena approves the pull request:
	// GitHub says that nothing fails, so the fix isn't pushed.
	if err := e.gh.FinishChecks(owner, name, cs.HeadSHA, map[string]string{"test": ""}); err != nil {
		t.Fatal(err)
	}
	e.q.mu.Lock()
	events := e.q.events
	e.q.events = nil
	e.q.mu.Unlock()
	if err := e.gh.Review(owner, name, 1, "lena", "APPROVED", ""); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if got, _ := e.outbox.Get(ctx, it.ID); got.Status != enum.OutboxPending || got.ChecksFix.NoLongerFails {
		t.Fatalf("an approval pushed a fix before Zunft saw the checks pass: %+v, %+v", got, got.ChecksFix)
	}
	// Now the check's event is handled, and Zunft looks.
	e.q.mu.Lock()
	e.q.events = events
	e.q.mu.Unlock()
	e.q.handled(t, e.svc)
	e.looked(t)
	ck := e.checks(t, wi)
	if ck.Status != enum.CheckPassed || ck.RunID == nil || *ck.RunID != fixRun || len(ck.Failures) != 1 || ck.Failures[0].Name != "test" {
		t.Fatalf("after it passed: %+v", ck)
	}
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxPending || it.ChecksFix == nil || !it.ChecksFix.NoLongerFails || !slices.Equal(it.ChecksFix.Checks, []string{"test"}) {
		t.Fatalf("the fix after the checks passed: %+v, %+v", it, it.ChecksFix)
	}
	// Jonas approves the pull request too: the fix still waits.
	if err := e.gh.Review(owner, name, 1, "jonas", "APPROVED", ""); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxPending || it.ApprovedOnGitHub != "" {
		t.Fatalf("an approval pushed a fix for checks that pass: %+v", it)
	}

	// The check fails once more: the same fix stands, and the next approval lets it go.
	if err := e.gh.FinishChecks(owner, name, cs.HeadSHA, map[string]string{"test": "--- FAIL: again"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	if ck := e.checks(t, wi); ck.Status != enum.CheckFailed || ck.RunID == nil || *ck.RunID != fixRun || !strings.Contains(ck.Failures[0].Log, "FAIL: again") {
		t.Fatalf("after it failed again: %+v", ck)
	}
	if err := e.gh.Review(owner, name, 1, "mira", "APPROVED", ""); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	// (GitHub names Lena, whose approval stands and came first.)
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxAcked || it.ApprovedOnGitHub != "lena" || it.ChecksFix.NoLongerFails {
		t.Fatalf("after one more approval: %+v, %+v", it, it.ChecksFix)
	}
}

// Zunft looks at the checks of an open pull request often while its commit is fresh, and less
// often the longer nothing changes (D127).
func TestLooksGetRarer(t *testing.T) {
	for _, c := range []struct{ quiet, want time.Duration }{
		{0, 3 * time.Minute}, {59 * time.Minute, 3 * time.Minute},
		{time.Hour, 15 * time.Minute}, {23 * time.Hour, 15 * time.Minute},
		{24 * time.Hour, time.Hour}, {30 * 24 * time.Hour, time.Hour},
	} {
		if got := pulls.LookEvery(c.quiet); got != c.want {
			t.Errorf("quiet for %s: every %s, want %s", c.quiet, got, c.want)
		}
	}

	const owner, name = "example-org", "payments-api"
	e := setup(t)
	ctx := t.Context()
	_, cs := e.openPull(t, "Show cents")
	now := time.Now()
	quietFor := func(d string) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, `UPDATE pull_request_check_looks SET changed_at = now() - $1::interval`, d); err != nil {
			t.Fatal(err)
		}
	}
	due := func(in time.Duration) int {
		t.Helper()
		d, err := e.svc.Due(ctx, now.Add(in))
		if err != nil {
			t.Fatal(err)
		}
		return len(d)
	}

	// Never looked at: due. The repository has no CI yet, which is a look all the same.
	if d, err := e.svc.Due(ctx, now); err != nil || len(d) != 1 || d[0].SHA != cs.HeadSHA {
		t.Fatalf("a new pull request: %+v, %v", d, err)
	}
	if n := e.swept(t, now); n != 1 {
		t.Fatalf("swept: %d", n)
	}
	if due(time.Minute) != 0 || due(4*time.Minute) != 1 {
		t.Fatalf("on a fresh commit: due after a minute %d, after four %d", due(time.Minute), due(4*time.Minute))
	}
	quietFor("2 hours")
	if due(4*time.Minute) != 0 || due(16*time.Minute) != 1 {
		t.Fatalf("after two quiet hours: due after four minutes %d, after sixteen %d", due(4*time.Minute), due(16*time.Minute))
	}
	quietFor("3 days")
	if due(16*time.Minute) != 0 || due(61*time.Minute) != 1 {
		t.Fatalf("after three quiet days: due after sixteen minutes %d, after sixty-one %d", due(16*time.Minute), due(61*time.Minute))
	}

	// A check run that runs is CI at work: Zunft looks often again.
	e.gh.StartCheck(owner, name, cs.HeadSHA, "build")
	if n := e.swept(t, now.Add(61*time.Minute)); n != 1 {
		t.Fatalf("swept: %d", n)
	}
	if due(4*time.Minute) != 1 {
		t.Fatal("while a check run runs, Zunft must look often")
	}
	// So does a result that changed, and one that stayed the same doesn't.
	quietFor("3 days")
	if err := e.gh.FinishChecks(owner, name, cs.HeadSHA, map[string]string{"build": ""}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	if due(4*time.Minute) != 1 {
		t.Fatal("after the checks passed, Zunft must look often")
	}
	quietFor("3 days")
	if n := e.swept(t, now.Add(61*time.Minute)); n != 1 {
		t.Fatalf("swept: %d", n)
	}
	if due(16*time.Minute) != 0 {
		t.Fatal("a look that found nothing new must not make Zunft look often")
	}

	// A new commit is looked at right away.
	sha, err := e.gh.Commit(owner, name, cs.Branch, "", map[string]string{"notes.md": "more\n"}, "Notes")
	if err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if d, err := e.svc.Due(ctx, now); err != nil || len(d) != 1 || d[0].SHA != sha {
		t.Fatalf("after a new commit: %+v, %v", d, err)
	}
}
