package pipeline

import (
	"testing"

	"github.com/google/uuid"

	"zunft/internal/enum"
	"zunft/internal/runs"
)

func run(status enum.RunStatus, reason enum.RunReason) *runs.Run {
	return &runs.Run{ID: uuid.New(), Status: status, Reason: reason}
}

func change(status enum.ChangeSetStatus) *Change { return &Change{Status: status} }

func pull(state enum.PullState, checks enum.CheckStatus) runs.PullRequest {
	p := runs.PullRequest{Number: 12, State: state, HeadSHA: "abc", BaseBranch: "main", URL: "https://github.com/example-org/payments-api/pull/12"}
	if checks != "" {
		p.Checks = &runs.Checks{HeadSHA: "abc", Status: checks}
	}
	return p
}

func TestWhereATaskStands(t *testing.T) {
	open, failing := pull(enum.PullOpen, enum.CheckPassed), pull(enum.PullOpen, enum.CheckFailed)
	for _, tc := range []struct {
		name string
		task Task
		want Standing
	}{
		{"not started", Task{}, Standing{StageImplement, StatePending, "Not started"}},
		{"queued", Task{Run: run(enum.RunQueued, enum.RunStart)}, Standing{StageImplement, StatePending, "Waits for a model slot"}},
		{"at work", Task{Run: run(enum.RunRunning, enum.RunStart)}, Standing{StageImplement, StateActive, "The Engineer is at work"}},
		{"stopped", Task{Run: run(enum.RunCancelled, enum.RunStart)}, Standing{StageImplement, StateFailed, "Stopped"}},
		{"too long", Task{Run: run(enum.RunTimedOut, enum.RunStart)}, Standing{StageImplement, StateFailed, "The run took too long"}},
		{"no result", Task{Run: run(enum.RunFailed, enum.RunStart)}, Standing{StageImplement, StateFailed, "The run ended without a result"}},

		// What the run handed in says more than the run, which may still wind down.
		{"checking", Task{Run: run(enum.RunRunning, enum.RunStart), Change: change(enum.ChangeSetChecking)}, Standing{StageImplement, StateActive, "Zunft checks the change"}},
		{"checked while the run winds down", Task{Run: run(enum.RunRunning, enum.RunStart), Change: change(enum.ChangeSetReviewing)}, Standing{StageReview, StatePending, "QA waits for the case's other tasks"}},
		{"question", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetQuestion)}, Standing{StageImplement, StateYou, "The Engineer asks you something"}},
		{"paused", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetPaused)}, Standing{StageImplement, StateYou, "Dependencies wait for a decision"}},
		{"rejected", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetRejected)}, Standing{StageImplement, StateFailed, "The change failed Zunft's checks"}},
		{"empty", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetEmpty)}, Standing{StageDone, StateDone, "No change needed"}},
		{"QA queued", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: &Change{Status: enum.ChangeSetReviewing, QA: enum.RunQueued}}, Standing{StageReview, StatePending, "QA waits for a model slot"}},
		{"QA at work", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: &Change{Status: enum.ChangeSetReviewing, QA: enum.RunRunning}}, Standing{StageReview, StateActive, "QA reviews the change"}},

		// Ship: the outbox and GitHub.
		{"ready", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady)}, Standing{StageShip, StateActive, "Proposing the push"}},
		{"ack", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxPending}}, Standing{StageShip, StateYou, "The change waits for your ack"}},
		{"pushing", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxRunning}}, Standing{StageShip, StateActive, "Pushing"}},
		{"push failed", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxFailed}}, Standing{StageShip, StateFailed, "The push failed"}},
		{"push rejected", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxRejected}}, Standing{StageDone, StateDone, "The push was rejected"}},
		{"taken back: someone else pushed to the pull request", Task{Run: run(enum.RunSucceeded, enum.RunChecks), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxWithdrawn, Moved: true}, Pulls: []runs.PullRequest{open}}, Standing{StageShip, StateCI, "#12 waits for a merge"}},
		{"taken back: someone else pushed to the branch", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxWithdrawn, Moved: true}}, Standing{StageDone, StateDone, "Not pushed"}},
		{"taken back with a pull request open", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxWithdrawn}, Pulls: []runs.PullRequest{open}}, Standing{StageDone, StateDone, "Not pushed"}},
		{"pushed as a branch", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxDone}, DefaultBranch: "main", AwaitsMerge: true}, Standing{StageShip, StateCI, "Pushed, waits for a merge into main"}},
		{"pushed, the case ended", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxDone}}, Standing{StageDone, StateDone, "Pushed"}},
		{"a person opens the pull request", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxDone, OpenPull: true}, AwaitsMerge: true}, Standing{StageShip, StateYou, "Pushed: open the pull request"}},
		{"merged as a branch", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: &Change{Status: enum.ChangeSetReady, Merged: true}, Push: &Push{Status: enum.OutboxDone}, DefaultBranch: "main", AwaitsMerge: true}, Standing{StageDone, StateDone, "Merged into main"}},
		{"pull request open", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxDone}, Pulls: []runs.PullRequest{open}}, Standing{StageShip, StateCI, "#12 waits for a merge"}},
		{"checks failed", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxDone}, Pulls: []runs.PullRequest{failing}}, Standing{StageShip, StateFailed, "Checks failed on #12"}},
		{"merged", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxDone}, Pulls: []runs.PullRequest{pull(enum.PullMerged, "")}}, Standing{StageDone, StateDone, "#12 merged"}},

		// Sent back: a run started on the task again makes the trip every change makes, and says
		// what it is for. A pushed change's task is in Implement while its fix is made, and not in
		// Ship one moment and in Implement the next.
		{"a fix waits for a slot", Task{Run: run(enum.RunQueued, enum.RunChecks), Pulls: []runs.PullRequest{failing}}, Standing{StageImplement, StatePending, "Waits for a model slot, to fix failed checks on #12"}},
		{"a fix is made", Task{Run: run(enum.RunRunning, enum.RunChecks), Pulls: []runs.PullRequest{failing}}, Standing{StageImplement, StateActive, "The Engineer fixes failed checks on #12"}},
		{"a fix is checked", Task{Run: run(enum.RunSucceeded, enum.RunChecks), Change: change(enum.ChangeSetChecking), Pulls: []runs.PullRequest{failing}}, Standing{StageImplement, StateActive, "Zunft checks the change"}},
		{"a fix is reviewed", Task{Run: run(enum.RunSucceeded, enum.RunChecks), Change: &Change{Status: enum.ChangeSetReviewing, QA: enum.RunRunning}, Pulls: []runs.PullRequest{failing}}, Standing{StageReview, StateActive, "QA reviews the change"}},
		{"a fix waits for the ack", Task{Run: run(enum.RunSucceeded, enum.RunChecks), Change: change(enum.ChangeSetReady), Push: &Push{Status: enum.OutboxPending, Fix: true}, Pulls: []runs.PullRequest{failing}}, Standing{StageShip, StateYou, "A fix for failing checks waits for your ack"}},
		{"a rebase", Task{Run: run(enum.RunRunning, enum.RunConflict), Pulls: []runs.PullRequest{open}}, Standing{StageImplement, StateActive, "The Engineer rebases #12 onto main"}},
		{"a revision", Task{Run: run(enum.RunRunning, enum.RunRevision), Round: 1, Rounds: 2}, Standing{StageImplement, StateActive, "The Engineer makes the changes QA asked for (round 1 of 2)"}},
		{"a revision waits", Task{Run: run(enum.RunQueued, enum.RunRevision), Round: 2, Rounds: 2}, Standing{StageImplement, StatePending, "Waits for a model slot, to make the changes QA asked for (round 2 of 2)"}},
		{"after an answer", Task{Run: run(enum.RunRunning, enum.RunAnswer)}, Standing{StageImplement, StateActive, "The Engineer goes on with the answer"}},
		// A person sent it back with their input (D136): the card says whose.
		{"input waits", Task{Run: run(enum.RunQueued, enum.RunInput), InputBy: "Lena"}, Standing{StageImplement, StatePending, "Waits for a model slot, to go on with Lena's input"}},
		{"on input", Task{Run: run(enum.RunRunning, enum.RunInput), InputBy: "Lena"}, Standing{StageImplement, StateActive, "The Engineer goes on with Lena's input"}},
		{"on input of someone gone", Task{Run: run(enum.RunRunning, enum.RunInput)}, Standing{StageImplement, StateActive, "The Engineer goes on with an engineer's input"}},
		{"input on a pushed change", Task{Run: run(enum.RunRunning, enum.RunInput), InputBy: "Lena", Pulls: []runs.PullRequest{open}}, Standing{StageImplement, StateActive, "The Engineer goes on with Lena's input"}},
		// Someone else pushed to the branch, so the push was refused (D137): the Engineer puts the
		// change on top of their commits.
		{"onto others' commits, waiting", Task{Run: run(enum.RunQueued, enum.RunMoved), Pulls: []runs.PullRequest{open}}, Standing{StageImplement, StatePending, "Waits for a model slot, to put the change on top of what was pushed to #12 since"}},
		{"onto others' commits", Task{Run: run(enum.RunRunning, enum.RunMoved), Pulls: []runs.PullRequest{open}}, Standing{StageImplement, StateActive, "The Engineer puts the change on top of what was pushed to #12 since"}},
		{"onto others' commits, no pull request", Task{Run: run(enum.RunRunning, enum.RunMoved)}, Standing{StageImplement, StateActive, "The Engineer puts the change on top of what was pushed to the branch since"}},
		{"a run on input failed on a pushed change", Task{Run: run(enum.RunFailed, enum.RunInput), InputBy: "Lena", Pulls: []runs.PullRequest{open}}, Standing{StageShip, StateCI, "#12 waits for a merge"}},
		{"after dependencies", Task{Run: run(enum.RunRunning, enum.RunDependencies)}, Standing{StageImplement, StateActive, "The Engineer goes on, now that its dependencies are decided"}},

		// A run on a pushed change that ended without a change leaves it as it was.
		{"a fix that was stopped", Task{Run: run(enum.RunCancelled, enum.RunChecks), Pulls: []runs.PullRequest{open}}, Standing{StageShip, StateCI, "#12 waits for a merge"}},
		{"a fix that failed", Task{Run: run(enum.RunTimedOut, enum.RunChecks), Pulls: []runs.PullRequest{failing}}, Standing{StageShip, StateFailed, "Checks failed on #12"}},

		// A decision on dependencies waits where the task is.
		{"dependencies at work", Task{Run: run(enum.RunRunning, enum.RunStart), Dependencies: 1}, Standing{StageImplement, StateYou, "Dependencies wait for approval"}},
		{"dependencies in review", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: &Change{Status: enum.ChangeSetReviewing, QA: enum.RunRunning}, Dependencies: 1}, Standing{StageReview, StateYou, "Dependencies wait for approval"}},
		{"dependencies, a question first", Task{Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetQuestion), Dependencies: 1}, Standing{StageImplement, StateYou, "The Engineer asks you something"}},
	} {
		if got := tc.task.Standing(); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// Whether a task is before Review or before Ship follows from its latest run and what that run
// handed in. The Engineer's code decides on the reviews without knowing the push: what it is
// told there must not change the answer.
func TestTheStageUpToShipNeedsNoPush(t *testing.T) {
	pushes := []*Push{nil}
	for _, s := range []enum.OutboxStatus{enum.OutboxPending, enum.OutboxAcked, enum.OutboxRunning, enum.OutboxDone, enum.OutboxFailed, enum.OutboxRejected, enum.OutboxSuperseded, enum.OutboxWithdrawn} {
		pushes = append(pushes, &Push{Status: s}, &Push{Status: s, Fix: true, OpenPull: true})
	}
	changes := []*Change{nil}
	for _, s := range []enum.ChangeSetStatus{
		enum.ChangeSetPending, enum.ChangeSetChecking, enum.ChangeSetReviewing, enum.ChangeSetReady, enum.ChangeSetRejected, enum.ChangeSetRevised,
		enum.ChangeSetQuestion, enum.ChangeSetEmpty, enum.ChangeSetMissing, enum.ChangeSetPaused, enum.ChangeSetContinued,
	} {
		changes = append(changes, change(s))
	}
	for _, status := range []enum.RunStatus{enum.RunQueued, enum.RunRunning, enum.RunSucceeded, enum.RunFailed, enum.RunCancelled, enum.RunTimedOut} {
		for _, c := range changes {
			bare := Task{Run: run(status, enum.RunStart), Change: c}
			for _, p := range pushes {
				for _, deps := range []int{0, 2} {
					for _, merge := range []bool{false, true} {
						full := bare
						full.Push, full.Dependencies, full.AwaitsMerge = p, deps, merge
						for _, before := range []Stage{StageReview, StageShip} {
							if bare.holds(before) != full.holds(before) {
								t.Errorf("run %s, change %+v, push %+v: before %s it holds its case back %v without the push, %v with it", status, c, p, before, bare.holds(before), full.holds(before))
							}
						}
					}
				}
			}
		}
	}
}

func TestWhatACasesTasksDoTogether(t *testing.T) {
	id := func() uuid.UUID { return uuid.New() }
	implementing := Task{ID: id(), Run: run(enum.RunRunning, enum.RunStart)}
	checked := Task{ID: id(), Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReviewing)}
	ready := Task{ID: id(), Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetReady)}
	empty := Task{ID: id(), Run: run(enum.RunSucceeded, enum.RunStart), Change: change(enum.ChangeSetEmpty)}
	// A pushed change whose checks failed: its fix doesn't hold the case's other tasks back, and
	// its own push is proposed whatever they do (D98, D127).
	fixing := Task{ID: id(), Run: run(enum.RunRunning, enum.RunChecks), Pulls: []runs.PullRequest{pull(enum.PullOpen, enum.CheckFailed)}}
	fixed := Task{ID: id(), Run: run(enum.RunSucceeded, enum.RunChecks), Change: change(enum.ChangeSetReady), Pulls: []runs.PullRequest{pull(enum.PullOpen, enum.CheckFailed)}}

	for _, tc := range []struct {
		name  string
		tasks []Task
		want  bool
	}{
		{"one still implemented", []Task{implementing, checked}, false},
		{"all checked", []Task{checked, checked}, true},
		{"one needed no change", []Task{empty, checked}, true},
		{"one fixes a pushed change", []Task{fixing, checked}, true},
		{"one never started", []Task{{ID: id()}, checked}, false},
	} {
		if got := ReviewsMayStart(tc.tasks); got != tc.want {
			t.Errorf("reviews may start, %s: %v", tc.name, got)
		}
	}
	for _, tc := range []struct {
		name  string
		tasks []Task
		of    Task
		want  bool
	}{
		{"another in review", []Task{checked, ready}, ready, false},
		{"another implemented", []Task{implementing, ready}, ready, false},
		{"all ready", []Task{ready, empty}, ready, true},
		{"a fix, another implemented", []Task{implementing, fixed}, fixed, true},
		{"another fixes a pushed change", []Task{fixing, ready}, ready, true},
		{"not a task of the case", []Task{ready}, empty, false},
	} {
		if got := PushMayBeProposed(tc.tasks, tc.of.ID); got != tc.want {
			t.Errorf("the push may be proposed, %s: %v", tc.name, got)
		}
	}
	// The board says why a reviewed change isn't proposed yet.
	got := Standings([]Task{implementing, ready})
	if want := (Standing{StageShip, StatePending, "The push waits for the case's other tasks"}); got[1] != want {
		t.Errorf("a push that waits: %+v, want %+v", got[1], want)
	}
	if got := Standings([]Task{ready, empty}); got[0].Status != "Proposing the push" {
		t.Errorf("a push that doesn't wait: %+v", got[0])
	}
}
