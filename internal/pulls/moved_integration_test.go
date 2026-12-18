package pulls_test

import (
	"log/slog"
	"strings"
	"testing"

	"zunft/internal/cases"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/outbox"
)

// waits proposes the push of a change and leaves it waiting for its ack.
func (e *env) waits(t *testing.T, cs engineer.ChangeSet) outbox.Item {
	t.Helper()
	it, err := e.outbox.ProposeChangeSet(t.Context(), cs)
	if err != nil || it.Status != enum.OutboxPending {
		t.Fatalf("the push that waits for its ack: %+v, %v", it, err)
	}
	return it
}

// theirs is a colleague's commit on a change's branch, pushed while Zunft isn't looking.
func (e *env) theirs(t *testing.T, cs engineer.ChangeSet, file string) string {
	t.Helper()
	sha, err := e.gh.Commit("example-org", "payments-api", cs.Branch, cs.Branch, map[string]string{file: "package main\n"}, "theirs")
	if err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	return sha
}

// takenBack has Zunft look at the branches of the pushes that wait, as it does once a minute,
// and says how many pushes it took back.
func (e *env) takenBack(t *testing.T) int {
	t.Helper()
	n, err := e.outbox.TakeBackMoved(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A push that waits for its ack while a colleague pushes to its branch isn't left for the ack to
// fail (D139): Zunft takes it back, and for a change a person's input asked for, starts the
// Engineer to put it on top of their commit. One ack is asked for, for the result.
func TestAWaitingPushIsPutOnTopOfWhatOthersPushed(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	cs1 := e.engineer(t, run, wi, "cents.go")
	// The branch's first push goes onto nothing: there is nothing to look at.
	first := e.waits(t, cs1)
	if n := e.takenBack(t); n != 0 {
		t.Fatalf("took back %d pushes of a branch that isn't pushed yet", n)
	}
	if it, _ := e.outbox.Get(ctx, first.ID); it.Status != enum.OutboxPending {
		t.Fatalf("the first push: %s", it.Status)
	}
	e.push(t, cs1)
	e.q.handled(t, e.svc)
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	cs2 := e.engineer(t, next, wi, "format_cents.go")
	it := e.waits(t, cs2)
	// Nobody pushed: it waits on.
	if n := e.takenBack(t); n != 0 {
		t.Fatalf("took back %d pushes whose branch is where it was", n)
	}
	at("ship, ship: The change waits for your ack")

	theirs := e.theirs(t, cs2, "theirs.go")
	if n := e.takenBack(t); n != 1 {
		t.Fatalf("took back %d pushes, want the one whose branch a colleague pushed to", n)
	}
	it, err = e.outbox.Get(ctx, it.ID)
	if err != nil || it.Status != enum.OutboxWithdrawn || it.Reason != "Someone else pushed to "+cs2.Branch+" after "+cs1.HeadSHA[:8]+"." {
		t.Fatalf("the push: %s, %q, %v", it.Status, it.Reason, err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err == nil {
		t.Error("a push that was taken back can still be acked")
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil {
		t.Fatalf("the task: %+v, %v", got, err)
	}
	carry := *got.LatestRun
	if carry.Reason != enum.RunMoved || carry.ContinuesRunID == nil || *carry.ContinuesRunID != next.ID || carry.Status != enum.RunQueued {
		t.Fatalf("the run after the push was taken back: %+v", carry)
	}
	at("implement, implement: Waits for a model slot, to put the change on top of what was pushed to #1 since")
	if cs := e.changeSet(t, cs2.ID); cs.Status != enum.ChangeSetContinued {
		t.Errorf("the change that can't be pushed: %s", cs.Status)
	}
	d, err := cases.New(e.pool, e.runs, e.outbox, findings.New(e.pool), slog.Default()).Detail(ctx, wi.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	told := false
	for _, ev := range d.Timeline {
		told = told || (ev.Text == "took back the push to example-org/payments-api" && strings.Contains(ev.Detail, "Someone else pushed"))
	}
	if !told {
		t.Errorf("the timeline doesn't say that the push was taken back: %+v", d.Timeline)
	}
	// The next look finds nothing more to do.
	if n := e.takenBack(t); n != 0 {
		t.Fatalf("the next look took back %d more", n)
	}

	// The run starts on the colleague's commit with the change's commits replayed, and its
	// change goes onto that commit.
	b, err := e.runs.Runs.Briefing(ctx, carry)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != theirs || !strings.Contains(b.Prompt, "## The branch moved") {
		t.Errorf("the run starts at %s, want the branch's new head %s; its briefing:\n%s", b.Base, theirs, b.Prompt)
	}
	cs3 := e.replays(t, carry, wi, cs2, "")
	if from, err := e.runs.Engineer.PushedFrom(ctx, cs3.RunID); err != nil || from != theirs {
		t.Errorf("its change goes onto %q, %v; want only onto %s", from, err, theirs)
	}
	e.waits(t, cs3)
	if n := e.takenBack(t); n != 0 {
		t.Fatalf("took back %d pushes of the change that is on top of the colleague's commit", n)
	}
	e.push(t, cs3)
	remote := e.gh.GitDir("example-org", "payments-api")
	for _, f := range []string{"cents.go", "format_cents.go", "theirs.go"} {
		git(t, remote, "cat-file", "-e", cs3.HeadSHA+":"+f)
	}
}

// A fix for failing checks that waits for its ack when a colleague pushes to the pull request is
// taken back too, and nothing is started for it: the checks of their commit count now (D127).
// The task stands where its pull request stands.
func TestAWaitingFixIsTakenBackWhenOthersPush(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	// The pull request has had the pushes Zunft makes on its own, so the fix waits for an ack.
	e.used(t, wi)
	fix, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if it.Status != enum.OutboxPending {
		t.Fatalf("the fix's push: %s", it.Status)
	}
	theirs := e.theirs(t, fix, "theirs.go")
	if n := e.takenBack(t); n != 1 {
		t.Fatalf("took back %d pushes, want the fix's", n)
	}
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxWithdrawn || !strings.Contains(it.Reason, "Someone else pushed to "+fix.Branch) {
		t.Fatalf("the fix's push: %s, %q", it.Status, it.Reason)
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.ID != fix.RunID {
		t.Fatalf("the task's latest run is %+v, %v; want the fix's own", got.LatestRun, err)
	}
	if c := e.changeSet(t, fix.ID); c.Status != enum.ChangeSetReady {
		t.Errorf("the fix: %s", c.Status)
	}
	if where := e.where(t, wi); where != "ship, ship: #1 waits for CI" {
		t.Errorf("the card: %q, want the pull request's own standing", where)
	}
	if p := e.gh.Pull("example-org", "payments-api", 1); p.HeadSHA != theirs {
		t.Errorf("the pull request is at %s, want the colleague's commit %s", p.HeadSHA, theirs)
	}
}

// The task done again from its base replaces the branch, and waits for its ack when a colleague
// pushes there: its push is taken back, and nothing puts it on top of their commit (D138). A
// branch that is gone is left to the push, which makes it anew.
func TestAWaitingRestartIsTakenBackWhenOthersPush(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, first, redo := e.restarted(t)
	it := e.waits(t, redo)
	theirs := e.theirs(t, redo, "theirs.go")
	if n := e.takenBack(t); n != 1 {
		t.Fatalf("took back %d pushes, want the redo's", n)
	}
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxWithdrawn || !strings.Contains(it.Reason, "after "+first.HeadSHA[:8]) {
		t.Fatalf("the redo's push: %s, %q; want it to name the commit Zunft pushed last, %s", it.Status, it.Reason, first.HeadSHA[:8])
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.ID != redo.RunID {
		t.Fatalf("the task's latest run is %+v, %v; want the redo's own", got.LatestRun, err)
	}
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Keep their file.")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.runs.Runs.Briefing(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if next.ContinuesRunID != nil || b.Base != theirs || b.Rebase != "" {
		t.Errorf("the run on the input: continues %v, starts at %s (rebase %q); want the branch's head %s as it is", next.ContinuesRunID, b.Base, b.Rebase, theirs)
	}
}

func TestAWaitingRestartOfADeletedBranchWaitsOn(t *testing.T) {
	e := setup(t)
	_, _, redo := e.restarted(t)
	it := e.waits(t, redo)
	git(t, e.gh.GitDir("example-org", "payments-api"), "update-ref", "-d", "refs/heads/"+redo.Branch)
	if n := e.takenBack(t); n != 0 {
		t.Fatalf("took back %d pushes of a branch that is gone", n)
	}
	if it, _ = e.outbox.Get(t.Context(), it.ID); it.Status != enum.OutboxPending {
		t.Fatalf("the redo's push: %s", it.Status)
	}
}

// A branch that is at a commit of the task's own was pushed by Zunft, whatever its record of
// that push says: one that reached the repository and failed after, or one that is being
// carried out during the look. The push that waits isn't taken back for it.
func TestAWaitingPushIsNotTakenBackForZunftsOwnCommit(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, _ := e.started(t, "Show cents")
	cs1 := e.engineer(t, run, wi, "cents.go")
	e.push(t, cs1)
	e.q.handled(t, e.svc)
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	cs2 := e.engineer(t, next, wi, "format_cents.go")
	e.push(t, cs2)
	e.q.handled(t, e.svc)
	// The branch is at the second change, and Zunft's record says that its push failed.
	if _, err := e.pool.Exec(ctx, `UPDATE outbox_items SET status = 'failed' WHERE change_set_id = $1`, cs2.ID); err != nil {
		t.Fatal(err)
	}
	again, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	redo := e.engineer(t, again, wi, "again.go")
	it := e.waits(t, redo)
	if n := e.takenBack(t); n != 0 {
		t.Fatalf("took back %d pushes over a commit of the task's own", n)
	}
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxPending {
		t.Fatalf("the push: %s, %q", it.Status, it.Reason)
	}
}
