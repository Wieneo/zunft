// Package pipeline says where a task stands on its way through its case, and what a case's tasks
// wait for together. Plain rules over what Zunft records: no model guesses here, nothing is
// stored, and nothing is read.
//
// The board shows what these rules say, and the code that starts QA's reviews and proposes pushes
// asks the same rules, so the two can't disagree.
//
// A task moves forward as its work is handed on: the Engineer's change is checked, QA reviews it,
// it is pushed and merged. It moves back only when a run is started on it again, and that run says
// why (enum.RunReason): failed checks, a branch that can't merge, QA's request for changes, an
// answer, a decision on dependencies, a person's input, a branch someone else pushed to, or a
// person who started it again. Such a run makes the trip every change makes, through Implement,
// Review and Ship.
package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"zunft/internal/enum"
	"zunft/internal/runs"
)

// Stage is a step of a case's way from what started it to done.
type Stage string

const (
	StageAudit     Stage = "audit"
	StageDesign    Stage = "design"
	StageImplement Stage = "implement"
	StageReview    Stage = "review"
	StageShip      Stage = "ship"
	// StagePost is Ship for a review of a person's pull request: it is posted, not pushed.
	StagePost   Stage = "post"
	StageVerify Stage = "verify"
	StageDone   Stage = "done"
)

var rank = map[Stage]int{
	StageAudit: 0, StageDesign: 1, StageImplement: 2, StageReview: 3, StageShip: 4, StagePost: 4, StageVerify: 5, StageDone: 9,
}

// Before says whether s comes before o on a case's way.
func (s Stage) Before(o Stage) bool { return rank[s] < rank[o] }

// State is how a case, one of its stages or one piece of its work is doing.
type State string

const (
	// StateYou: it waits for a person's decision.
	StateYou State = "you"
	// StateFailed: nothing moves any more, and nobody was asked.
	StateFailed State = "failed"
	// StateActive: an agent or Zunft is at work.
	StateActive State = "active"
	// StateCI: it waits for GitHub, for checks or a merge.
	StateCI State = "ci"
	// StatePending: its turn hasn't come.
	StatePending State = "pending"
	StateDone    State = "done"
	// StateClosed is a case a person closed.
	StateClosed State = "closed"
)

// Urgency lists the states of unfinished work, from what needs a person most.
var Urgency = []State{StateYou, StateFailed, StateActive, StateCI, StatePending}

// Standing is where a piece of work stands: its stage, its state there, and both in a few words.
type Standing struct {
	Stage  Stage
	State  State
	Status string
}

// Task is what Zunft records about a task that says where it stands.
type Task struct {
	ID uuid.UUID
	// Run is the task's latest run: nil before the first.
	Run *runs.Run
	// Change is what that run handed in: nil until it submitted its result. An earlier run's
	// change says nothing about where the task stands now.
	Change *Change
	// Round is which of QA's requests for changes the run answers, of Rounds (D102): for a run
	// that revises a change.
	Round, Rounds int
	// InputBy is who sent the task back with the input the run works on (D136): for a run on a
	// person's input. Empty when that person is gone.
	InputBy string
	// Push is the outbox's push of Change: nil while none is proposed.
	Push *Push
	// Pulls are the task's pull requests: the one in its repository, and for a task from before a
	// task changed one repository only (D112), those in the others.
	Pulls []runs.PullRequest
	// Dependencies is how many of its runs' requests for dependencies wait for a decision (D99).
	Dependencies int
	// DefaultBranch is its repository's.
	DefaultBranch string
	// AwaitsMerge: a change pushed as a branch, without a pull request, waits for its merge into
	// the default branch (D111). So it is in a case that is open and whose finding, if it has one,
	// is. In a case that ended, and once the finding is gone or dismissed, the push is its end.
	AwaitsMerge bool
}

// Change is what a run handed in.
type Change struct {
	Status enum.ChangeSetStatus
	// QA is the status of QA's latest run on it before the ack (D102): empty until QA started.
	QA enum.RunStatus
	// Merged: Zunft saw the change, pushed as a branch, on the default branch (D111).
	Merged bool
}

// Push is the outbox's push of a change.
type Push struct {
	Status enum.OutboxStatus
	// Fix: it goes onto the task's pull request, whose checks failed.
	Fix bool
	// OpenPull: Zunft pushed the branch and a person opens the pull request, so that they are its
	// author (D124).
	OpenPull bool
	// Moved: someone else pushed to the branch, so the push was refused (D137), or taken back
	// while it waited for its ack (D139).
	Moved bool
}

// Pushed says whether a change of the task is on GitHub already, in a pull request that is open.
// What its Engineer does then is a fix on top, and the rest of its case doesn't wait for it
// (D98, D127).
func (t Task) Pushed() bool { return t.openPull() != nil }

func (t Task) openPull() *runs.PullRequest {
	for i := range t.Pulls {
		if t.Pulls[i].State == enum.PullOpen {
			return &t.Pulls[i]
		}
	}
	return nil
}

// AwaitsPull says whether the task's pushed change waits for a person to open its pull request:
// the push left that to them, and neither a pull request nor a merge came since.
func (t Task) AwaitsPull() bool {
	return t.Change != nil && t.Change.Status == enum.ChangeSetReady && !t.Change.Merged &&
		t.Push != nil && t.Push.Status == enum.OutboxDone && t.Push.OpenPull && len(t.Pulls) == 0 && t.AwaitsMerge
}

// Standing says where the task stands. Its stage up to Ship follows from its latest run and what
// that run handed in alone: the push and the pull requests only say where in Ship it is, and
// whether it is done.
func (t Task) Standing() Standing {
	s := t.stand()
	if t.Dependencies > 0 && s.Stage != StageDone && s.State != StateYou {
		s.State, s.Status = StateYou, "Dependencies wait for approval"
	}
	return s
}

func (t Task) stand() Standing {
	run := t.Run
	switch {
	case run == nil:
		return Standing{StageImplement, StatePending, "Not started"}
	case t.Change != nil:
		// The run handed in its result: that says more than the run, which may still wind down.
		return t.handedIn()
	case run.Status == enum.RunQueued:
		return Standing{StageImplement, StatePending, "Waits for a model slot" + t.purpose()}
	case run.Status == enum.RunRunning:
		return Standing{StageImplement, StateActive, t.atWork()}
	}
	// The run ended and handed in nothing, so nothing changed. A change that is pushed is as it
	// was: its pull request says where the task stands. That holds for a fix Zunft stopped because
	// the checks it was to fix don't fail any more (D127), and for one that failed.
	if t.Pushed() {
		return t.onGitHub()
	}
	switch run.Status {
	case enum.RunCancelled:
		return Standing{StageImplement, StateFailed, "Stopped"}
	case enum.RunTimedOut:
		return Standing{StageImplement, StateFailed, "The run took too long"}
	}
	return Standing{StageImplement, StateFailed, "The run ended without a result"}
}

// atWork says what the Engineer's run does, from why it was started.
func (t Task) atWork() string {
	switch t.Run.Reason {
	case enum.RunChecks:
		return "The Engineer fixes failed checks" + t.onPull()
	case enum.RunConflict:
		if pr := t.openPull(); pr != nil {
			return fmt.Sprintf("The Engineer rebases #%d onto %s", pr.Number, pr.BaseBranch)
		}
		return "The Engineer rebases the branch"
	case enum.RunRevision:
		return "The Engineer makes the changes QA asked for" + t.round()
	case enum.RunAnswer:
		return "The Engineer goes on with the answer"
	case enum.RunDependencies:
		return "The Engineer goes on, now that its dependencies are decided"
	case enum.RunInput:
		return "The Engineer goes on with " + t.input()
	case enum.RunMoved:
		return "The Engineer puts the change on top of what was pushed" + t.toPull()
	}
	return "The Engineer is at work"
}

// purpose says what a queued run is for, to read after "Waits for a model slot": nothing for a
// run that does the task from the start.
func (t Task) purpose() string {
	switch t.Run.Reason {
	case enum.RunChecks:
		return ", to fix failed checks" + t.onPull()
	case enum.RunConflict:
		if pr := t.openPull(); pr != nil {
			return fmt.Sprintf(", to rebase #%d onto %s", pr.Number, pr.BaseBranch)
		}
		return ", to rebase the branch"
	case enum.RunRevision:
		return ", to make the changes QA asked for" + t.round()
	case enum.RunAnswer:
		return ", to go on with the answer"
	case enum.RunDependencies:
		return ", to go on now that its dependencies are decided"
	case enum.RunInput:
		return ", to go on with " + t.input()
	case enum.RunMoved:
		return ", to put the change on top of what was pushed" + t.toPull()
	}
	return ""
}

// input names the input a run works on by who gave it.
func (t Task) input() string {
	if t.InputBy == "" {
		return "an engineer's input"
	}
	return t.InputBy + "'s input"
}

// toPull names where someone else pushed: the task's pull request, or its branch.
func (t Task) toPull() string {
	if pr := t.openPull(); pr != nil {
		return fmt.Sprintf(" to #%d since", pr.Number)
	}
	return " to the branch since"
}

func (t Task) onPull() string {
	if pr := t.openPull(); pr != nil {
		return fmt.Sprintf(" on #%d", pr.Number)
	}
	return ""
}

func (t Task) round() string {
	if t.Round > 0 && t.Rounds > 0 {
		return fmt.Sprintf(" (round %d of %d)", t.Round, t.Rounds)
	}
	return ""
}

// handedIn is where the task stands once its latest run submitted its result.
func (t Task) handedIn() Standing {
	switch c := t.Change; c.Status {
	case enum.ChangeSetPending, enum.ChangeSetChecking:
		return Standing{StageImplement, StateActive, "Zunft checks the change"}
	case enum.ChangeSetQuestion:
		return Standing{StageImplement, StateYou, "The Engineer asks you something"}
	case enum.ChangeSetPaused:
		return Standing{StageImplement, StateYou, "Dependencies wait for a decision"}
	case enum.ChangeSetContinued, enum.ChangeSetRevised:
		// The run that goes on from it is queued with this status, so this is seen for a moment.
		return Standing{StageImplement, StateActive, "Goes on in a new run"}
	case enum.ChangeSetRejected:
		return Standing{StageImplement, StateFailed, "The change failed Zunft's checks"}
	case enum.ChangeSetMissing:
		return Standing{StageImplement, StateFailed, "The change wasn't uploaded"}
	case enum.ChangeSetEmpty:
		return Standing{StageDone, StateDone, "No change needed"}
	case enum.ChangeSetReviewing:
		switch c.QA {
		case "":
			// QA starts on a case's changes together, once all of them are there (D113).
			return Standing{StageReview, StatePending, "QA waits for the case's other tasks"}
		case enum.RunQueued:
			return Standing{StageReview, StatePending, "QA waits for a model slot"}
		}
		return Standing{StageReview, StateActive, "QA reviews the change"}
	}
	return t.shipping()
}

// shipping is where a change stands that is checked and reviewed: the outbox and GitHub take it
// from here.
func (t Task) shipping() Standing {
	p := t.Push
	if p == nil {
		return Standing{StageShip, StateActive, "Proposing the push"}
	}
	switch p.Status {
	case enum.OutboxPending:
		if p.Fix {
			return Standing{StageShip, StateYou, "A fix for failing checks waits for your ack"}
		}
		return Standing{StageShip, StateYou, "The change waits for your ack"}
	case enum.OutboxAcked, enum.OutboxRunning:
		return Standing{StageShip, StateActive, "Pushing"}
	case enum.OutboxFailed:
		return Standing{StageShip, StateFailed, "The push failed"}
	case enum.OutboxRejected:
		return Standing{StageDone, StateDone, "The push was rejected"}
	case enum.OutboxSuperseded, enum.OutboxWithdrawn:
		// Zunft took the push back because someone else pushed to the branch (D139): the change
		// isn't pushed, and the task stands where its pull request stands, with their commits.
		if p.Moved && len(t.Pulls) > 0 {
			return t.onGitHub()
		}
		return Standing{StageDone, StateDone, "Not pushed"}
	}
	if len(t.Pulls) > 0 {
		return t.onGitHub()
	}
	switch {
	case t.Change.Merged:
		return Standing{StageDone, StateDone, "Merged into " + t.DefaultBranch}
	case t.AwaitsPull():
		return Standing{StageShip, StateYou, "Pushed: open the pull request"}
	case t.AwaitsMerge:
		return Standing{StageShip, StateCI, "Pushed, waits for a merge into " + t.DefaultBranch}
	}
	return Standing{StageDone, StateDone, "Pushed"}
}

// onGitHub is where a task's pushed change stands on GitHub. A task from before a task changed
// one repository only (D112) can have pull requests in several: it stands where the first one
// that isn't done stands.
func (t Task) onGitHub() Standing {
	switch len(t.Pulls) {
	case 0:
		return Standing{StageDone, StateDone, "Pushed"}
	case 1:
		return pullStanding(&t.Pulls[0])
	}
	merged := 0
	for i := range t.Pulls {
		p := &t.Pulls[i]
		if s := pullStanding(p); s.State != StateDone {
			s.Status += " in " + repoOf(p)
			return s
		}
		if p.State == enum.PullMerged {
			merged++
		}
	}
	if merged == len(t.Pulls) {
		return Standing{StageDone, StateDone, fmt.Sprintf("All %d pull requests merged", merged)}
	}
	return Standing{StageDone, StateDone, fmt.Sprintf("%d of %d pull requests merged, the others closed", merged, len(t.Pulls))}
}

// pullStanding is where a pull request stands.
func pullStanding(pr *runs.PullRequest) Standing {
	switch pr.State {
	case enum.PullMerged:
		return Standing{StageDone, StateDone, fmt.Sprintf("#%d merged", pr.Number)}
	case enum.PullClosed:
		return Standing{StageDone, StateDone, fmt.Sprintf("#%d closed without merging", pr.Number)}
	}
	switch {
	// What CI said about an earlier commit says nothing about the head, whose own checks Zunft
	// hasn't seen done yet (D126).
	case pr.Checks == nil || pr.Checks.HeadSHA != pr.HeadSHA:
		return Standing{StageShip, StateCI, fmt.Sprintf("#%d waits for CI", pr.Number)}
	case pr.Checks.Status == enum.CheckFailed:
		return Standing{StageShip, StateFailed, fmt.Sprintf("Checks failed on #%d", pr.Number)}
	// Nothing failed, and commit statuses haven't reported: the task says which, since one may
	// wait for a review and not for CI (D127).
	case pr.Checks.Status == enum.CheckPending:
		return Standing{StageShip, StateCI, fmt.Sprintf("#%d waits for %s", pr.Number, named(pr.Checks.Pending))}
	}
	return Standing{StageShip, StateCI, fmt.Sprintf("#%d waits for a merge", pr.Number)}
}

// named lists up to two checks by name, and counts the rest.
func named(checks []string) string {
	switch n := len(checks); {
	case n == 0:
		return "CI"
	case n <= 2:
		return strings.Join(checks, " and ")
	default:
		return fmt.Sprintf("%s, %s and %d more checks", checks[0], checks[1], n-2)
	}
}

// repoOf is a pull request's repository, from its address: …/<owner>/<repo>/pull/<number>.
func repoOf(p *runs.PullRequest) string {
	parts := strings.Split(strings.TrimRight(p.URL, "/"), "/")
	if len(parts) >= 4 && parts[len(parts)-2] == "pull" {
		return parts[len(parts)-3]
	}
	return "another repository"
}

// What a case's tasks do together. A case's tasks are the parts of one change, one for each
// repository it touches (D112): reviewed or pushed one by one as each Engineer finishes, nobody
// sees whether they fit, and a part that fails leaves the others out as half a change.

// holds says whether the rest of the task's case waits for it to reach a stage. A task whose
// change is pushed doesn't hold the others back: what happens on it is a fix on top.
func (t Task) holds(before Stage) bool {
	return !t.Pushed() && t.Standing().Stage.Before(before)
}

// ReviewsMayStart says whether QA may start on the checked changes of a case, given all the
// case's tasks: once none of them is still on its way to Review (D113). A task that needed no
// change is through.
func ReviewsMayStart(tasks []Task) bool {
	return !slices.ContainsFunc(tasks, func(t Task) bool { return t.holds(StageReview) })
}

// PushMayBeProposed says whether the push of a task's reviewed change may be proposed, given all
// the tasks of its case: once none of them is still on its way to Ship, so that the case's acks
// come together (D113), or at once when the task's change was pushed before: a fix on top of it
// doesn't wait (D98, D127).
func PushMayBeProposed(tasks []Task, id uuid.UUID) bool {
	i := slices.IndexFunc(tasks, func(t Task) bool { return t.ID == id })
	if i < 0 {
		return false
	}
	return tasks[i].Pushed() || !slices.ContainsFunc(tasks, func(t Task) bool { return t.holds(StageShip) })
}

// Standings is where each task of a case stands, given all of them. It adds what only the case
// says: a reviewed change whose push waits for the case's other tasks.
func Standings(tasks []Task) []Standing {
	out := make([]Standing, len(tasks))
	for i, t := range tasks {
		out[i] = t.Standing()
		if t.Change != nil && t.Change.Status == enum.ChangeSetReady && t.Push == nil &&
			out[i].State == StateActive && !PushMayBeProposed(tasks, t.ID) {
			out[i].State, out[i].Status = StatePending, "The push waits for the case's other tasks"
		}
	}
	return out
}
