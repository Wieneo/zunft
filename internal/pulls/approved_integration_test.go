package pulls_test

import (
	"strings"
	"testing"

	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/outbox"
)

// openPull has Zunft open a pull request for a new ticket, as after an engineer's ack.
func (e *env) openPull(t *testing.T, title string) (engineer.WorkItem, engineer.ChangeSet) {
	t.Helper()
	wi, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.runs.Engineer.StartEngineer(t.Context(), e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs := e.engineer(t, run, wi, "first.go")
	e.push(t, cs)
	e.q.handled(t, e.svc)
	return wi, cs
}

// failAndFix fails CI at a commit and plays the Engineer's follow-up fix; it returns the fix's
// outbox item, which may have been acked already.
func (e *env) failAndFix(t *testing.T, wi engineer.WorkItem, sha, file string) (engineer.ChangeSet, outbox.Item) {
	t.Helper()
	cs := e.workOnFix(t, wi, sha, file)
	it, err := e.outbox.ProposeChangeSet(t.Context(), cs)
	if err != nil {
		t.Fatal(err)
	}
	return cs, it
}

// workOnFix fails CI at a commit and plays the Engineer's follow-up fix, before anyone proposes
// its push: the caller decides how, as the worker would.
func (e *env) workOnFix(t *testing.T, wi engineer.WorkItem, sha, file string) engineer.ChangeSet {
	t.Helper()
	if err := e.gh.FinishChecks("example-org", "payments-api", sha, map[string]string{"test": "--- FAIL: " + file}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	w, err := e.runs.Engineer.WorkItem(t.Context(), wi.ID)
	if err != nil || w.PullRequest.Checks == nil || w.PullRequest.Checks.HeadSHA != sha || w.PullRequest.Checks.RunID == nil {
		t.Fatalf("no fix started at %s: %+v, %v", sha, w.PullRequest.Checks, err)
	}
	run, err := e.runs.Runs.Run(t.Context(), *w.PullRequest.Checks.RunID)
	if err != nil {
		t.Fatal(err)
	}
	return e.engineer(t, run, wi, file)
}

// Once a person approved Zunft's pull request on GitHub, its fixes for failing checks go without
// an ack, at most three, each named in a comment; then they wait again (D98).
func TestApprovedFixesGoWithoutAck(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	if err := e.gh.Review("example-org", "payments-api", 1, "lena", "APPROVED", "Looks right"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest.ApprovedBy != "lena" {
		t.Fatalf("approval: %+v", w.PullRequest)
	}

	head := cs.HeadSHA
	for i := 1; i <= 3; i++ {
		fix, it := e.failAndFix(t, wi, head, "fix"+string(rune('0'+i))+".go")
		if it.Status != enum.OutboxAcked || it.ApprovedOnGitHub != "lena" {
			t.Fatalf("fix %d: %+v", i, it)
		}
		if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
			t.Fatal(err)
		}
		done, _ := e.outbox.Get(ctx, it.ID)
		p := e.gh.Pull("example-org", "payments-api", 1)
		if done.Status != enum.OutboxDone || p.HeadSHA != fix.HeadSHA {
			t.Fatalf("fix %d pushed: %+v, head %s", i, done, p.HeadSHA)
		}
		last := p.Comments[len(p.Comments)-1].Body
		for _, want := range []string{"without an ack in Zunft, because @lena approved", "test", "of at most 3"} {
			if !strings.Contains(last, want) {
				t.Errorf("fix %d's comment lacks %q: %s", i, want, last)
			}
		}
		e.q.handled(t, e.svc)
		head = fix.HeadSHA
	}
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest.AutoPushes != 3 {
		t.Fatalf("auto pushes: %d", w.PullRequest.AutoPushes)
	}
	// The fourth waits for an engineer.
	if _, it := e.failAndFix(t, wi, head, "fix4.go"); it.Status != enum.OutboxPending || it.ApprovedOnGitHub != "" {
		t.Fatalf("the fourth fix: %+v", it)
	}
}

// The propose-time auto-ack holds on the path production runs: production proposes through
// ProposeCaseChanges, so an approved fix is acked there too, not only on a direct ProposeChangeSet
// call (D98).
func TestApprovedFixAcksThroughTheWorkerPath(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	if err := e.gh.Review("example-org", "payments-api", 1, "lena", "APPROVED", "Looks right"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)

	// The worker proposes through ProposeCaseChanges; with the approval standing, the fix is
	// acked at propose time all the same.
	fix := e.workOnFix(t, wi, cs.HeadSHA, "fix.go")
	if err := e.outbox.ProposeCaseChanges(ctx, wi.ID); err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ForChangeSet(ctx, fix.ID)
	if err != nil || it == nil || it.Status != enum.OutboxAcked || it.ApprovedOnGitHub != "lena" {
		t.Fatalf("the fix proposed through the worker path: %+v, %v", it, err)
	}
	// The backstop leaves the acked push standing.
	if err := e.outbox.ProposeWaitingChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if it, _ = e.outbox.ForChangeSet(ctx, fix.ID); it.Status != enum.OutboxAcked {
		t.Fatalf("the backstop disturbed the acked fix: %+v", it)
	}
}

// A fix that waits goes when a person approves; a dismissed approval doesn't count; and a fix
// never pushes over a commit someone else pushed after the one it starts from.
func TestApprovalLetsWaitingFixGo(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	if err := e.gh.Review("example-org", "payments-api", 1, "lena", "APPROVED", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.gh.Dismiss("example-org", "payments-api", 1); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	fix, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if it.Status != enum.OutboxPending {
		t.Fatalf("with the approval dismissed, the fix must wait: %+v", it)
	}
	if err := e.gh.Review("example-org", "payments-api", 1, "jonas", "APPROVED", ""); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	it, _ = e.outbox.Get(ctx, it.ID)
	if it.Status != enum.OutboxAcked || it.ApprovedOnGitHub != "jonas" {
		t.Fatalf("after jonas approved: %+v", it)
	}
	// Someone pushes before Zunft does: Zunft doesn't push over it.
	if _, err := e.gh.Commit("example-org", "payments-api", fix.Branch, "", map[string]string{"theirs.md": "x\n"}, "Theirs"); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	if it.Status != enum.OutboxFailed || !strings.Contains(it.Error, "someone else pushed") {
		t.Fatalf("pushing over someone else's commit: %+v", it)
	}
	if p := e.gh.Pull("example-org", "payments-api", 1); p.HeadSHA == fix.HeadSHA {
		t.Fatal("Zunft pushed over it")
	}
	// The fix is left there: once someone else pushed, the failure is theirs (D127). Only a
	// change a person's input asked for is put on top of what they pushed (D137).
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.ID != fix.RunID {
		t.Fatalf("after the refused fix the task's latest run is %+v, %v; want the fix's own", got.LatestRun, err)
	}
	if c, err := e.runs.Engineer.ChangeSet(ctx, fix.ID); err != nil || c.Status != enum.ChangeSetReady {
		t.Errorf("the refused fix: %+v, %v", c.Status, err)
	}
}
