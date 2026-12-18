package pulls_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=T"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// engineer plays an Engineer run of a ticket: it commits a file on the ticket's branch, from
// where its briefing starts, and uploads the change, which Zunft checks.
func (e *env) engineer(t *testing.T, run runs.Run, wi engineer.WorkItem, file string) engineer.ChangeSet {
	t.Helper()
	ctx := t.Context()
	if run.Status == enum.RunQueued {
		started, _, err := e.runs.Runs.Start(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		run = started
	}
	b, err := e.runs.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Added " + file}); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "work")
	git(t, "", "clone", "-q", e.repo.Remote, work)
	git(t, work, "fetch", "-q", "origin", b.Base)
	git(t, work, "checkout", "-q", "-B", b.Branch, "FETCH_HEAD")
	base := git(t, work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, file), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-q", "-m", "add "+file)
	bundle := filepath.Join(t.TempDir(), "b.bundle")
	git(t, work, "bundle", "create", "-q", bundle, base+".."+b.Branch)
	raw, _ := os.ReadFile(bundle)
	cs, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: b.Branch, BaseSHA: base, HeadSHA: git(t, work, "rev-parse", b.Branch), Bundle: raw})
	if err != nil {
		t.Fatal(err)
	}
	if cs, err = e.runs.Engineer.FinishCheck(ctx, cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	return cs
}

// push proposes, acks and carries out a change set's push.
func (e *env) push(t *testing.T, cs engineer.ChangeSet) string {
	t.Helper()
	ctx := t.Context()
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	// A push Zunft makes on its own is acked already (D140).
	if it.Status == enum.OutboxPending {
		if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	if it.Status != enum.OutboxDone {
		t.Fatalf("push: %+v", it)
	}
	return it.Result
}

// looked hands the queued looks at checks to the service, as the job would a minute after GitHub
// reported that a check finished.
func (e *env) looked(t *testing.T) {
	t.Helper()
	e.q.mu.Lock()
	looks := e.q.checks
	e.q.checks = nil
	e.q.mu.Unlock()
	for _, l := range looks {
		id, sha, _ := strings.Cut(l, " ")
		if err := e.svc.Checks(t.Context(), uuid.MustParse(id), sha); err != nil {
			t.Fatal(err)
		}
	}
}

// swept looks at the checks of every pull request that is due at a time, as the worker's sweep
// does every minute; it says how many were.
func (e *env) swept(t *testing.T, at time.Time) int {
	t.Helper()
	due, err := e.svc.Due(t.Context(), at)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range due {
		if err := e.svc.Checks(t.Context(), l.PullID, l.SHA); err != nil {
			t.Fatal(err)
		}
	}
	return len(due)
}

// checks is what Zunft knows of the checks of a task's pull request, nil if nothing yet.
func (e *env) checks(t *testing.T, wi engineer.WorkItem) *runs.Checks {
	t.Helper()
	w, err := e.runs.Engineer.WorkItem(t.Context(), wi.ID)
	if err != nil || w.PullRequest == nil {
		t.Fatalf("the task's pull request: %+v, %v", w.PullRequest, err)
	}
	return w.PullRequest.Checks
}

// When CI fails on the commit Zunft pushed, the task shows the failing check with its log, and
// the Engineer tries a fix on top of it, which goes onto the same pull request after an ack. When
// someone else pushed after Zunft, the failure is left to them.
func TestChecksFailOnZunftsPullRequest(t *testing.T) {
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
	e.q.handled(t, e.svc) // the pull request's own events

	// One check still runs: Zunft waits.
	e.gh.StartCheck("example-org", "payments-api", cs.HeadSHA, "lint")
	if err := e.gh.FinishChecks("example-org", "payments-api", cs.HeadSHA, map[string]string{
		"test": "2026-12-11T10:00:00.0000000Z === RUN TestCents\n2026-12-11T10:00:00.1000000Z --- FAIL: TestCents (0.00s)\n    cents_test.go:9: got 10, want 10.00\nFAIL",
	}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	if ck := e.checks(t, wi); ck != nil {
		t.Fatalf("a running check run must make Zunft wait: %+v", ck)
	}
	// Now all are done: lint passed, test failed.
	e.gh.Repo("example-org", "payments-api").Checks[0].Status, e.gh.Repo("example-org", "payments-api").Checks[0].Conclusion = "completed", "success"
	if err := e.gh.FinishChecks("example-org", "payments-api", cs.HeadSHA, map[string]string{"test": "--- FAIL: TestCents (0.00s)\n    cents_test.go:9: got 10, want 10.00\nFAIL"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	w, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || w.PullRequest == nil || w.PullRequest.Checks == nil {
		t.Fatalf("the task's pull request: %+v, %v", w.PullRequest, err)
	}
	ck := w.PullRequest.Checks
	if ck.Status != enum.CheckFailed || len(ck.Failures) != 1 || ck.Failures[0].Name != "test" || ck.RunID == nil || ck.HeadSHA != cs.HeadSHA {
		t.Fatalf("checks: %+v", ck)
	}
	if !strings.Contains(ck.Failures[0].Log, "--- FAIL: TestCents") || strings.Contains(ck.Failures[0].Log, "2026-12-11T") {
		t.Errorf("the log, without timestamps: %q", ck.Failures[0].Log)
	}

	// The follow-up run starts from the commit that failed, on the same branch, and knows why.
	fix, err := e.runs.Runs.Run(ctx, *ck.RunID)
	if err != nil || fix.Role != "engineer" || fix.WorkItemID == nil || *fix.WorkItemID != wi.ID || fix.Reason != enum.RunChecks {
		t.Fatalf("follow-up run: %+v, %v", fix, err)
	}
	b, err := e.runs.Runs.Briefing(ctx, fix)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != cs.HeadSHA || b.Branch != cs.Branch || !strings.Contains(b.Prompt, "## The checks that failed") ||
		!strings.Contains(b.Prompt, "pull request #1") || !strings.Contains(b.Prompt, "got 10, want 10.00") {
		t.Fatalf("briefing: base %s, branch %s\n%s", b.Base, b.Branch, b.Prompt)
	}
	fixCS := e.engineer(t, fix, wi, "cents_fix.go")
	if fixCS.BaseSHA != cs.HeadSHA {
		t.Fatalf("the fix starts at %s, want %s", fixCS.BaseSHA, cs.HeadSHA)
	}
	it, err := e.outbox.ProposeChangeSet(ctx, fixCS)
	if err != nil || it.ChecksFix == nil || it.ChecksFix.Number != 1 || len(it.ChecksFix.Checks) != 1 {
		t.Fatalf("the fix's item: %+v, %v", it, err)
	}
	if res := e.push(t, fixCS); !strings.Contains(res, "Updated pull request #1") {
		t.Fatalf("pushing the fix: %s", res)
	}
	p := e.gh.Pull("example-org", "payments-api", 1)
	if p.HeadSHA != fixCS.HeadSHA || git(t, "", "-C", e.gh.GitDir("example-org", "payments-api"), "merge-base", "--is-ancestor", cs.HeadSHA, fixCS.HeadSHA) != "" {
		t.Fatalf("the pull request's head: %s", p.HeadSHA)
	}
	e.q.handled(t, e.svc)

	// CI fails again on the fix's commit: the Engineer starts again, and its one comment on the
	// pull request is edited, not added to (D133).
	before := len(e.gh.Pull("example-org", "payments-api", 1).Comments)
	if err := e.gh.FinishChecks("example-org", "payments-api", fixCS.HeadSHA, map[string]string{"test": "--- FAIL: TestCents\n    cents_test.go:9: got 10, want 10.00\nFAIL"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	comments := e.gh.Pull("example-org", "payments-api", 1).Comments
	if len(comments) != before {
		t.Fatalf("a second failure added a comment: %d -> %d", before, len(comments))
	}
	// The first comment was the notice; it now names the fix's commit.
	if comments[0].ID == 0 || !strings.HasPrefix(comments[0].Body, "### 🔧 Zunft is fixing the failing checks\n\nChecks failed on") || !strings.Contains(comments[0].Body, "**⏳ Fix** → Push → CI") || !strings.Contains(comments[0].Body, fixCS.HeadSHA[:8]) {
		t.Fatalf("the notice wasn't edited for the new failure: %+v", comments[0])
	}

	// Someone else pushes on top, and CI fails there: no run.
	other, err := e.gh.Commit("example-org", "payments-api", cs.Branch, "", map[string]string{"notes.md": "mine\n"}, "Notes")
	if err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if err := e.gh.FinishChecks("example-org", "payments-api", other, map[string]string{"test": "FAIL"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	w, _ = e.runs.Engineer.WorkItem(ctx, wi.ID)
	if ck := w.PullRequest.Checks; ck.HeadSHA != other || ck.RunID != nil || !strings.Contains(ck.Note, "Someone else pushed") {
		t.Fatalf("after someone else's push: %+v", ck)
	}
}
