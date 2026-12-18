package pulls_test

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"zunft/internal/cases"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/outbox"
	"zunft/internal/runs"
)

// conflicts moves the default branch so that the task's pull request can't be merged any more:
// it gets the file the branch added, with other content. It returns the rebase the Engineer is
// started on.
func (e *env) conflicts(t *testing.T, wi engineer.WorkItem, file string) runs.Run {
	t.Helper()
	ctx := t.Context()
	if _, err := e.gh.Commit("example-org", "payments-api", "main", "", map[string]string{file: "package main\n\nconst moved = 0\n"}, "Move "+file); err != nil {
		t.Fatal(err)
	}
	e.cacheSync(t)
	if err := e.svc.Conflicts(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.Reason != enum.RunConflict {
		t.Fatalf("the rebase: %+v, %v", got.LatestRun, err)
	}
	return *got.LatestRun
}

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

// used has the pull request counted as having had all the pushes Zunft makes on its own, so the
// next one waits for an ack.
func (e *env) used(t *testing.T, wi engineer.WorkItem) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), `UPDATE pull_requests SET auto_pushes = $2 WHERE work_item_id = $1`, wi.ID, outbox.MaxAutoPushes); err != nil {
		t.Fatal(err)
	}
}

// notices are the bodies of the comments on the task's pull request.
func (e *env) notices(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, c := range e.gh.Pull("example-org", "payments-api", 1).Comments {
		out = append(out, c.Body)
	}
	return out
}

// After the ack of a change, the fixes for its pull request's failing checks go without one, at
// most three (D140). Nobody has to approve the pull request first. Each is told in the one
// comment Zunft keeps about the checks, which is edited in place; then a fix waits again.
func TestFixesGoWithoutAck(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")

	head := cs.HeadSHA
	var pushed []string
	for i := 1; i <= 3; i++ {
		fix, it := e.failAndFix(t, wi, head, "fix"+string(rune('0'+i))+".go")
		if it.Status != enum.OutboxAcked || !it.WithoutAck || it.DecidedBy != "" {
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
		pushed = append(pushed, fix.HeadSHA[:8])
		// One comment, edited: what was pushed, the Engineer's summary, and every push so far.
		notes := e.notices(t)
		if len(notes) != 1 {
			t.Fatalf("after fix %d the pull request has %d comments, want the one notice: %q", i, len(notes), notes)
		}
		want := []string{
			"Zunft pushed a fix for the failing checks `test` to `" + fix.Branch + "` as `" + fix.HeadSHA[:8] + "`. CI runs on it now.",
			"> Added fix" + string(rune('0'+i)) + ".go",
			"Pushed by Zunft without an engineer's ack:",
		}
		for n, sha := range pushed {
			want = append(want, fmt.Sprintf("- `%s`: a fix for the failing checks `test` (push %d of at most 3)", sha, n+1))
		}
		if i < 3 {
			want = append(want, "Zunft makes at most 3 such pushes on a pull request, fixes for failing checks and rebases together. After that, a push waits")
		} else {
			want = append(want, "Zunft has made its 3 such pushes on this pull request")
		}
		for _, w := range want {
			if !strings.Contains(notes[0], w) {
				t.Errorf("fix %d: the notice lacks %q:\n%s", i, w, notes[0])
			}
		}
		e.q.handled(t, e.svc)
		head = fix.HeadSHA
	}
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest.AutoPushes != 3 {
		t.Fatalf("pushes without an ack: %d", w.PullRequest.AutoPushes)
	}
	// The case's story says that Zunft let them go.
	d, err := cases.New(e.pool, e.runs, e.outbox, findings.New(e.pool), slog.Default()).Detail(ctx, wi.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	told := false
	for _, ev := range d.Timeline {
		told = told || (ev.Text == "let the push to example-org/payments-api go without an ack" && strings.Contains(ev.Detail, "failing checks"))
	}
	if !told {
		t.Errorf("the timeline doesn't say that Zunft pushed without an ack: %+v", d.Timeline)
	}

	// The fourth waits for an engineer, and the notice says that it will.
	if _, it := e.failAndFix(t, wi, head, "fix4.go"); it.Status != enum.OutboxPending || it.WithoutAck {
		t.Fatalf("the fourth fix: %+v", it)
	}
	e.said(t, []string{
		"Checks failed on `" + cs.Branch + "` at `" + head[:8] + "`: `test`.",
		"**A fix by Zunft's Engineer waits for an engineer's ack in Zunft** before it is pushed, because Zunft made its 3 pushes without an ack on this pull request.",
		"(push 3 of at most 3)",
		"Zunft has made its 3 such pushes on this pull request, fixes for failing checks and rebases together. The next push waits for an engineer's ack in Zunft.",
	}, "is fixing them")
}

// Once the fix's commit passes CI, the notice says so and keeps what Zunft pushed.
func TestTheNoticeSaysThatTheFixPasses(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	fix, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if err := e.gh.FinishChecks("example-org", "payments-api", fix.HeadSHA, map[string]string{"test": ""}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	notes := e.notices(t)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "### ✅ Checks pass\n\nChecks pass on `"+fix.Branch+"` at `"+fix.HeadSHA[:8]+"`.") ||
		!strings.Contains(notes[0], "- `"+fix.HeadSHA[:8]+"`: a fix for the failing checks `test`") {
		t.Errorf("the notice once the fix passes: %q", notes)
	}
}

// The push Zunft makes on its own is acked on the path production runs too: production proposes
// through ProposeCaseChanges, not only through a direct ProposeChangeSet call.
func TestFixAcksItselfThroughTheWorkerPath(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	fix := e.workOnFix(t, wi, cs.HeadSHA, "fix.go")
	if err := e.outbox.ProposeCaseChanges(ctx, wi.ID); err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ForChangeSet(ctx, fix.ID)
	if err != nil || it == nil || it.Status != enum.OutboxAcked || !it.WithoutAck {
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

// A fix Zunft acked itself never pushes over a commit someone else pushed after the one it
// starts from, and is left there: the failure is theirs now (D127).
func TestAFixNeverPushesOverOthers(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	fix, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if it.Status != enum.OutboxAcked || !it.WithoutAck {
		t.Fatalf("the fix: %+v", it)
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
	// The pull request is told that the fix wasn't pushed, not of a push that didn't happen.
	e.said(t, []string{"Someone else pushed to `" + fix.Branch + "`, so Zunft didn't push the fix for the failing checks `test` over their commits."},
		"Zunft pushed a fix", "Pushed by Zunft", "is fixing them")
}

// A fix that someone pushed after is not acked by Zunft: it waits, and is taken back at the next
// look (D139).
func TestAFixWaitsWhenOthersPushedBeforeItWasProposed(t *testing.T) {
	e := setup(t)
	wi, cs := e.openPull(t, "Show cents")
	fix := e.workOnFix(t, wi, cs.HeadSHA, "fix.go")
	e.theirs(t, fix, "theirs.go")
	it := e.waits(t, fix)
	if it.WithoutAck {
		t.Fatalf("the fix: %+v", it)
	}
	if n := e.takenBack(t); n != 1 {
		t.Fatalf("took back %d pushes, want the fix's", n)
	}
}

// A rebase of a pull request's branch that can't be merged any more goes without an ack too,
// when every commit on the branch is Zunft's (D140): it replaces only those. It counts with the
// fixes, and is told in the comment about the conflict.
func TestARebaseGoesWithoutAck(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	rebase := e.conflicts(t, wi, "first.go")
	redone := e.engineer(t, rebase, wi, "rebased.go")
	it, err := e.outbox.ProposeChangeSet(ctx, redone)
	if err != nil || it.Status != enum.OutboxAcked || !it.WithoutAck || it.ChecksFix != nil {
		t.Fatalf("the rebase's push: %+v, %v", it, err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	p := e.gh.Pull("example-org", "payments-api", 1)
	if done, _ := e.outbox.Get(ctx, it.ID); done.Status != enum.OutboxDone || p.HeadSHA != redone.HeadSHA || p.HeadSHA == cs.HeadSHA {
		t.Fatalf("the rebase pushed: %+v, head %s", done, p.HeadSHA)
	}
	notes := e.notices(t)
	if len(notes) != 1 {
		t.Fatalf("the pull request has %d comments, want the one notice about the conflict: %q", len(notes), notes)
	}
	for _, want := range []string{
		"Zunft rebased `" + redone.Branch + "` onto the current `main` and pushed it as `" + redone.HeadSHA[:8] + "`.",
		"> Added rebased.go",
		"- `" + redone.HeadSHA[:8] + "`: the branch rebased onto `main` (push 1 of at most 3)",
		"After that, a push waits for an engineer's ack in Zunft.",
	} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the notice lacks %q:\n%s", want, notes[0])
		}
	}
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest.AutoPushes != 1 {
		t.Fatalf("pushes without an ack: %d", w.PullRequest.AutoPushes)
	}
	// The branch merges again: the notice says so, and keeps what Zunft pushed.
	e.q.handled(t, e.svc)
	e.cacheSync(t)
	if err := e.svc.Conflicts(ctx); err != nil {
		t.Fatal(err)
	}
	notes = e.notices(t)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "### ✅ Mergeable again\n\nThe branch can be merged into `main` again.") || !strings.Contains(notes[0], "the branch rebased onto `main`") {
		t.Errorf("the notice once the branch merges again: %q", notes)
	}
}

// A rebase waits for an ack once the pull request has had its pushes without one.
func TestARebaseWaitsOnceThePushesAreUsed(t *testing.T) {
	e := setup(t)
	wi, _ := e.openPull(t, "Show cents")
	rebase := e.conflicts(t, wi, "first.go")
	e.used(t, wi)
	redone := e.engineer(t, rebase, wi, "rebased.go")
	if it := e.waits(t, redone); it.WithoutAck {
		t.Fatalf("the rebase's push: %+v", it)
	}
}

// A rebase replaces the branch's commits. Where one of them is someone else's, under Zunft's,
// that is for a person to decide: the rebase waits for an ack.
func TestARebaseOverSomeoneElsesCommitWaits(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	// A colleague pushes, and a person's input has Zunft push on top of their commit.
	e.theirs(t, cs, "theirs.go")
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	onTop := e.engineer(t, next, wi, "format_cents.go")
	e.push(t, onTop)
	e.q.handled(t, e.svc)
	if own, err := e.runs.Engineer.OnlyZunftPushed(ctx, wi.ID, onTop.HeadSHA); err != nil || own {
		t.Fatalf("only Zunft pushed to the branch: %v, %v; a colleague's commit is under Zunft's", own, err)
	}
	rebase := e.conflicts(t, wi, "first.go")
	redone := e.engineer(t, rebase, wi, "rebased.go")
	if it := e.waits(t, redone); it.WithoutAck {
		t.Fatalf("the rebase's push: %+v", it)
	}
	// The comment about the merge says that the rebase waits, and why (D141).
	notes := e.notices(t)
	want := "**A rebase by Zunft's Engineer waits for an engineer's ack in Zunft** before it is pushed, because `" + cs.Branch + "` carries commits that aren't Zunft's, and a rebase replaces them."
	if last := notes[len(notes)-1]; !strings.Contains(last, want) {
		t.Errorf("the comment about the merge lacks %q:\n%s", want, last)
	}
}

// Fixes and rebases count together: a rebase after a fix is the pull request's second push
// without an ack, and each notice numbers its own.
func TestFixesAndRebasesShareThePushes(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	_, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	rebase := e.conflicts(t, wi, "first.go")
	redone := e.engineer(t, rebase, wi, "rebased.go")
	it, err := e.outbox.ProposeChangeSet(ctx, redone)
	if err != nil || it.Status != enum.OutboxAcked || !it.WithoutAck {
		t.Fatalf("the rebase's push: %+v, %v", it, err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest.AutoPushes != 2 {
		t.Fatalf("pushes without an ack: %d", w.PullRequest.AutoPushes)
	}
	notes := e.notices(t)
	if len(notes) != 2 || !strings.Contains(notes[0], "a fix for the failing checks `test` (push 1 of at most 3)") ||
		!strings.Contains(notes[1], "the branch rebased onto `main` (push 2 of at most 3)") || strings.Contains(notes[1], "a fix for") {
		t.Errorf("the notices: %q", notes)
	}
}
