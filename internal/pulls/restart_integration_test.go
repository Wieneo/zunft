package pulls_test

import (
	"strings"
	"testing"

	"zunft/internal/engineer"
	"zunft/internal/enum"
)

// restarted is a task whose change is pushed and that an engineer then starts again: the
// Engineer does it from the task's base, and hands in a change that replaces the branch.
func (e *env) restarted(t *testing.T) (engineer.WorkItem, engineer.ChangeSet, engineer.ChangeSet) {
	t.Helper()
	wi, run, _ := e.started(t, "Show cents")
	first := e.engineer(t, run, wi, "cents.go")
	e.push(t, first)
	e.q.handled(t, e.svc)
	again, err := e.runs.Engineer.StartEngineer(t.Context(), e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Reason != enum.RunStart {
		t.Fatalf("the run a person started again: %+v", again)
	}
	redo := e.engineer(t, again, wi, "cents_again.go")
	if redo.BaseSHA == first.HeadSHA {
		t.Fatalf("the task done again starts on the pushed branch, at %s; want the task's base", redo.BaseSHA)
	}
	return wi, first, redo
}

// A task that is done again from its base replaces what Zunft pushed for it before.
func TestARestartReplacesWhatZunftPushed(t *testing.T) {
	e := setup(t)
	_, first, redo := e.restarted(t)
	e.push(t, redo)
	p := e.gh.Pull("example-org", "payments-api", 1)
	if p.HeadSHA != redo.HeadSHA || p.HeadSHA == first.HeadSHA {
		t.Errorf("the pull request is at %s, want the task done again, %s", p.HeadSHA, redo.HeadSHA)
	}
}

// It doesn't replace what someone else pushed to the branch since (D138): the push is refused
// and their commit stays. Nothing puts the redo on top of it, which can't be done; input on the
// task goes on from the branch as it is.
func TestARestartDoesNotPushOverOthers(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, first, redo := e.restarted(t)
	theirs := e.refused(t, redo, "theirs.go")
	e.q.handled(t, e.svc)
	it, err := e.outbox.ForChangeSet(ctx, redo.ID)
	if err != nil || it == nil || !strings.Contains(it.Error, "after "+first.HeadSHA[:8]) {
		t.Fatalf("the refused push: %+v, %v; want it to name the commit Zunft pushed last, %s", it, err, first.HeadSHA[:8])
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.ID != redo.RunID {
		t.Fatalf("after the refused push the task's latest run is %+v, %v; want the redo's own", got.LatestRun, err)
	}
	// Acked again, it is refused again: the branch is where the colleague left it.
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	if again, _ := e.outbox.Get(ctx, it.ID); again.Status != enum.OutboxFailed {
		t.Errorf("acked again: %s", again.Status)
	}
	if p := e.gh.Pull("example-org", "payments-api", 1); p.HeadSHA != theirs {
		t.Fatalf("the branch is at %s, want the colleague's commit %s", p.HeadSHA, theirs)
	}

	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Keep their file.")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.runs.Runs.Briefing(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if next.ContinuesRunID != nil || b.Base != theirs || b.Continue || b.Rebase != "" {
		t.Errorf("the run on the input: continues %v, starts at %s (continue %v, rebase %q); want the branch's head %s as it is", next.ContinuesRunID, b.Base, b.Continue, b.Rebase, theirs)
	}
}

// Where the branch is gone, nobody's commits are there to push over: the task done again makes
// it anew.
func TestARestartMakesADeletedBranchAnew(t *testing.T) {
	e := setup(t)
	_, _, redo := e.restarted(t)
	remote := e.gh.GitDir("example-org", "payments-api")
	git(t, remote, "update-ref", "-d", "refs/heads/"+redo.Branch)
	e.push(t, redo)
	if head := git(t, remote, "rev-parse", "refs/heads/"+redo.Branch); head != redo.HeadSHA {
		t.Errorf("the branch is at %s, want the task done again, %s", head, redo.HeadSHA)
	}
}
