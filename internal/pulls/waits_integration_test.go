package pulls_test

import (
	"strings"
	"testing"

	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/outbox"
)

// waitingFix is a fix for failing checks that waits for an ack, on a pull request that has had
// the pushes Zunft makes on its own.
func (e *env) waitingFix(t *testing.T) (engineer.WorkItem, engineer.ChangeSet, engineer.ChangeSet, outbox.Item) {
	t.Helper()
	wi, cs := e.openPull(t, "Show cents")
	e.used(t, wi)
	fix, it := e.failAndFix(t, wi, cs.HeadSHA, "fix.go")
	if it.Status != enum.OutboxPending {
		t.Fatalf("the fix's push: %+v", it)
	}
	return wi, cs, fix, it
}

// said checks the one comment on the task's pull request: what it says, and what it doesn't.
func (e *env) said(t *testing.T, want []string, not ...string) {
	t.Helper()
	notes := e.notices(t)
	if len(notes) != 1 {
		t.Fatalf("%d comments on the pull request, want Zunft's one: %q", len(notes), notes)
	}
	for _, w := range want {
		if !strings.Contains(notes[0], w) {
			t.Errorf("the comment lacks %q:\n%s", w, notes[0])
		}
	}
	for _, n := range not {
		if strings.Contains(notes[0], n) {
			t.Errorf("the comment says %q:\n%s", n, notes[0])
		}
	}
}

const waitsForAck = "waits for an engineer's ack in Zunft"

// A fix that waits for an ack says so in the comment Zunft keeps on the pull request, with why
// Zunft didn't push it on its own and where to decide (D141). Once an engineer acks it, the
// same comment says that it was pushed and who acked it: no second comment tells it again.
func TestTheNoticeSaysThatAFixWaits(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs, fix, it := e.waitingFix(t)
	e.said(t, []string{
		"Checks failed on `" + cs.Branch + "` at `" + cs.HeadSHA[:8] + "`: `test`.",
		"**A fix by Zunft's Engineer " + waitsForAck + "** before it is pushed, because Zunft made its 3 pushes without an ack on this pull request.",
		"[Open the task in Zunft](https://zunft.example.com/work/tasks/" + wi.ID.String() + ")",
		// How it looks (D147): a headline, what waits in a box, where the fix is, small print.
		"### ❌ Checks failed\n\n", "\n\n> [!IMPORTANT]\n> **A fix by Zunft's Engineer",
		"\n\n✅ Fix → **⏳ Push waits for an ack** → CI", "<sub>Zunft keeps this comment current as its work goes on.</sub>",
	}, "is fixing them")

	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	if p := e.gh.Pull("example-org", "payments-api", 1); p.HeadSHA != fix.HeadSHA {
		t.Fatalf("the pull request is at %s, want the fix %s", p.HeadSHA, fix.HeadSHA)
	}
	e.said(t, []string{
		"Zunft pushed a fix for the failing checks `test` to `" + fix.Branch + "` as `" + fix.HeadSHA[:8] + "`; " + e.user.DisplayName + " acked it in Zunft. CI runs on it now.",
		"### 🚀 Zunft pushed a fix\n\n",
		"<details>\n<summary>What the Engineer changed</summary>\n\n> Added fix.go\n\n</details>",
		"\n\n✅ Fix → ✅ Push → **⏳ CI**",
	}, waitsForAck, "Pushed by Zunft without an engineer's ack", "[!IMPORTANT]")
}

// What becomes of a fix that waited and wasn't pushed is said in the same comment, which never
// goes on saying that the fix waits.
func TestTheNoticeSaysWhyAWaitingFixWasNotPushed(t *testing.T) {
	the := "the fix for the failing checks `test`"
	t.Run("dropped", func(t *testing.T) {
		e := setup(t)
		_, _, _, it := e.waitingFix(t)
		if _, err := e.outbox.Reject(t.Context(), e.user, it.ID, "Not like this.", false); err != nil {
			t.Fatal(err)
		}
		e.said(t, []string{"An engineer dropped " + the + " in Zunft. Nothing was pushed."}, waitsForAck, "Not like this")
	})
	t.Run("rejected and sent back", func(t *testing.T) {
		e := setup(t)
		_, _, _, it := e.waitingFix(t)
		if _, err := e.outbox.Reject(t.Context(), e.user, it.ID, "Fix the test, not the code.", true); err != nil {
			t.Fatal(err)
		}
		e.said(t, []string{"An engineer sent " + the + " back to Zunft's Engineer with new input."}, waitsForAck, "Fix the test")
	})
	t.Run("sent back with input", func(t *testing.T) {
		e := setup(t)
		wi, _, _, _ := e.waitingFix(t)
		if _, err := e.outbox.SendBack(t.Context(), e.user, wi.ID, "Call it FormatCents."); err != nil {
			t.Fatal(err)
		}
		e.said(t, []string{"An engineer sent " + the + " back to Zunft's Engineer with new input."}, waitsForAck, "FormatCents")
	})
	t.Run("replaced", func(t *testing.T) {
		e := setup(t)
		ctx := t.Context()
		wi, _, _, _ := e.waitingFix(t)
		again, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
		if err != nil {
			t.Fatal(err)
		}
		redo := e.engineer(t, again, wi, "cents_again.go")
		if it, err := e.outbox.ProposeChangeSet(ctx, redo); err != nil || it.Status != enum.OutboxPending {
			t.Fatalf("the task done again: %+v, %v", it, err)
		}
		e.said(t, []string{"A newer version of the change replaces " + the + ", which waited for an ack."}, waitsForAck)
	})
	t.Run("someone else pushed", func(t *testing.T) {
		e := setup(t)
		_, _, fix, _ := e.waitingFix(t)
		e.theirs(t, fix, "theirs.go")
		if n := e.takenBack(t); n != 1 {
			t.Fatalf("took back %d pushes, want the fix's", n)
		}
		e.said(t, []string{"Someone else pushed to `" + fix.Branch + "`, so Zunft took back " + the + ", which waited for an ack."}, waitsForAck)
	})
}

// A rebase that waits says so in the comment about the merge, with its own reason: the pushes
// are used, or the branch carries someone else's commit, which a rebase replaces. Acked, it is
// told there too.
func TestTheNoticeSaysThatARebaseWaits(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, cs := e.openPull(t, "Show cents")
	rebase := e.conflicts(t, wi, "first.go")
	e.used(t, wi)
	redone := e.engineer(t, rebase, wi, "rebased.go")
	it := e.waits(t, redone)
	e.said(t, []string{
		"The default branch moved, and `" + cs.Branch + "` can no longer be merged into `main`.",
		"**A rebase by Zunft's Engineer " + waitsForAck + "** before it is pushed, because Zunft made its 3 pushes without an ack on this pull request.",
		"/work/tasks/" + wi.ID.String(),
	}, "is rebasing")
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	e.said(t, []string{
		"Zunft rebased `" + cs.Branch + "` onto the current `main` and pushed it as `" + redone.HeadSHA[:8] + "`; " + e.user.DisplayName + " acked it in Zunft.",
	}, waitsForAck)
}

// A new version of the change that a person's input asked for has no comment Zunft keeps: its
// acked push is still told in a comment of its own.
func TestANewVersionKeepsItsOwnComment(t *testing.T) {
	e := setup(t)
	wi, _ := e.openPull(t, "Show cents")
	next, err := e.outbox.SendBack(t.Context(), e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	again := e.engineer(t, next, wi, "format_cents.go")
	e.push(t, again)
	e.said(t, []string{
		"### 🚀 New version of this change\n\nZunft pushed a new version of this change (" + again.HeadSHA[:8] + "); " + e.user.DisplayName + " approved it in Zunft.",
		"<summary>What the Engineer changed</summary>\n\n> Added format_cents.go",
	})
}
