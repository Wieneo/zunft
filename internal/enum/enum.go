// Package enum names the values of the columns that say where work stands: a run's status, a
// change set's, an outbox item's, and so on. Each type is one column's vocabulary, so the compiler
// keeps a run's status apart from a change set's, and a misspelt value doesn't build. The database
// holds the same lists as CHECK constraints; a test compares the two.
//
// The package imports nothing of Zunft: the generated queries use its types (sqlc.yaml), and so
// does every package above them.
package enum

// RunStatus is where an agent's run stands (runs.status).
type RunStatus string

const (
	// RunQueued: the run waits for a worker and a model slot.
	RunQueued RunStatus = "queued"
	// RunRunning: a worker runs it.
	RunRunning RunStatus = "running"
	// RunSucceeded: the agent ended on its own. Whether it submitted a result is another matter.
	RunSucceeded RunStatus = "succeeded"
	// RunFailed: the run broke, or was given up after its retries.
	RunFailed RunStatus = "failed"
	// RunCancelled: a person or Zunft stopped it.
	RunCancelled RunStatus = "cancelled"
	// RunTimedOut: it ran past its deadline.
	RunTimedOut RunStatus = "timed_out"
)

// Active reports whether the run is still to end.
func (s RunStatus) Active() bool { return s == RunQueued || s == RunRunning }

// RunReason is why a run was started (runs.reason). It is set when the run is created, so nothing
// has to work it out afterwards from what else names the run.
type RunReason string

const (
	// RunStart: the run does its work from the start: the first run, one a person started again,
	// or a retry of a failed one.
	RunStart RunReason = "start"
	// RunChecks: the Engineer fixes failed checks of the task's pull request (D97).
	RunChecks RunReason = "checks"
	// RunConflict: the Engineer rebases the task's branch, which can't merge any more (D133).
	RunConflict RunReason = "conflict"
	// RunDependencies: the Engineer goes on with a paused change, now that its dependencies are
	// decided (D99).
	RunDependencies RunReason = "dependencies"
	// RunAnswer: the Engineer goes on with an engineer's answer to its question (D100).
	RunAnswer RunReason = "answer"
	// RunRevision: the Engineer makes the changes QA asked for (D102).
	RunRevision RunReason = "revision"
	// RunInput: the Engineer goes on with a person's input on the task, or their reason for
	// rejecting its push (D136): from the task's commits, wherever they are.
	RunInput RunReason = "input"
	// RunMoved: the Engineer puts a change on top of what someone else pushed to the task's
	// branch after the commit the change starts from, which is why its push was refused (D137).
	RunMoved RunReason = "moved"
)

// Continues reports whether a run for this reason always goes on from an earlier run's commits,
// not from the task's base. A run on a person's input does when the task's commits aren't pushed:
// its ContinuesRunID says so.
func (r RunReason) Continues() bool {
	return r == RunDependencies || r == RunAnswer || r == RunRevision || r == RunMoved
}

// ChangeSetStatus is where the change of one Engineer run stands (change_sets.status). The moves
// between them are engineer's (its changeSetMoves).
type ChangeSetStatus string

const (
	// ChangeSetPending: the run submitted its result; the runner hasn't uploaded the commits yet.
	ChangeSetPending ChangeSetStatus = "pending"
	// ChangeSetChecking: uploaded; Zunft checks it (it applies, the secret scan, its size).
	ChangeSetChecking ChangeSetStatus = "checking"
	// ChangeSetReviewing: it passed the checks; QA reviews it before the ack (D102).
	ChangeSetReviewing ChangeSetStatus = "reviewing"
	// ChangeSetReady: checked, and reviewed where QA runs: the outbox takes it from here.
	ChangeSetReady ChangeSetStatus = "ready"
	// ChangeSetRejected: it failed Zunft's checks.
	ChangeSetRejected ChangeSetStatus = "rejected"
	// ChangeSetRevised: QA asked for changes, and a later run makes them (D102).
	ChangeSetRevised ChangeSetStatus = "revised"
	// ChangeSetQuestion: the run asked a question instead; its commits are kept for the run
	// that continues the task with the answer (D100).
	ChangeSetQuestion ChangeSetStatus = "question"
	// ChangeSetEmpty: the run changed nothing.
	ChangeSetEmpty ChangeSetStatus = "empty"
	// ChangeSetMissing: the run ended without uploading its change.
	ChangeSetMissing ChangeSetStatus = "missing"
	// ChangeSetPaused: the run's dependencies wait for a person's decision (D99).
	ChangeSetPaused ChangeSetStatus = "paused"
	// ChangeSetContinued: a later run took the task on: after those decisions, an answer, or a
	// person's input (D136).
	ChangeSetContinued ChangeSetStatus = "continued"
)

// OutboxStatus is where a write that needs an ack stands (outbox_items.status).
type OutboxStatus string

const (
	// OutboxPending: it waits for a person's ack.
	OutboxPending OutboxStatus = "pending"
	// OutboxAcked: acked; the worker hasn't started it.
	OutboxAcked OutboxStatus = "acked"
	// OutboxRunning: the worker carries it out.
	OutboxRunning OutboxStatus = "running"
	// OutboxDone: carried out.
	OutboxDone OutboxStatus = "done"
	// OutboxFailed: carrying it out failed; it can be acked again.
	OutboxFailed OutboxStatus = "failed"
	// OutboxRejected: a person said no, with a reason.
	OutboxRejected OutboxStatus = "rejected"
	// OutboxSuperseded: a newer change of the task replaced it before the ack.
	OutboxSuperseded OutboxStatus = "superseded"
	// OutboxWithdrawn: Zunft took it back, e.g. a review of a pull request that closed.
	OutboxWithdrawn OutboxStatus = "withdrawn"
)

// OutboxKind is what an outbox item writes (outbox_items.kind).
type OutboxKind string

const (
	// OutboxPushChangeSet pushes a task's change as a branch.
	OutboxPushChangeSet OutboxKind = "push_change_set"
	// OutboxPostReview posts QA's review on a pull request.
	OutboxPostReview OutboxKind = "post_review"
)

// CaseStatus is whether a case is still worked on (cases.status). Where an open case stands is
// worked out from what belongs to it (package cases), not stored.
type CaseStatus string

const (
	// CaseOpen: something in it is still to do or to decide.
	CaseOpen CaseStatus = "open"
	// CaseDone: everything in it shipped or was decided.
	CaseDone CaseStatus = "done"
	// CaseClosed: a person closed it, with a reason.
	CaseClosed CaseStatus = "closed"
)

// CaseKind is what started a case (cases.kind).
type CaseKind string

const (
	// CaseKindTask: a change someone asked for.
	CaseKindTask CaseKind = "task"
	// CaseKindFinding: a finding someone, or an automatic fix, took on.
	CaseKindFinding CaseKind = "finding"
	// CaseKindReview: a review of a person's pull request or branch.
	CaseKindReview CaseKind = "review"
)

// DesignStatus is where the Architect's plan stands (designs.status).
type DesignStatus string

const (
	// DesignDrafting: the Architect works on it.
	DesignDrafting DesignStatus = "drafting"
	// DesignProposed: it waits for an engineer.
	DesignProposed DesignStatus = "proposed"
	// DesignApproved: an engineer, or Zunft where every quote was found, approved it.
	DesignApproved DesignStatus = "approved"
	// DesignFailed: the Architect's run failed.
	DesignFailed DesignStatus = "failed"
	// DesignSkipped: the Architect produced none; the Engineer works from the task as written.
	DesignSkipped DesignStatus = "skipped"
)

// SplitStatus is where a review in parts stands (review_splits.status).
type SplitStatus string

const (
	SplitRunning   SplitStatus = "running"
	SplitDone      SplitStatus = "done"
	SplitFailed    SplitStatus = "failed"
	SplitCancelled SplitStatus = "cancelled"
)

// PartStatus is where one part of a review in parts stands (review_parts.status).
type PartStatus string

const (
	// PartPending: not started yet.
	PartPending PartStatus = "pending"
	// PartRunning: its latest run is queued or at work.
	PartRunning PartStatus = "running"
	// PartDone: its run submitted a review.
	PartDone PartStatus = "done"
	// PartFailed: given up after its attempts, or never started.
	PartFailed PartStatus = "failed"
)

// PartKind is what a part of a review in parts does (review_parts.kind).
type PartKind string

const (
	// PartKindPart: QA reviews some of the change's files.
	PartKindPart PartKind = "part"
	// PartKindOCR: the OpenCodeReview pass reviews the whole change beside QA (D134).
	PartKindOCR PartKind = "ocr"
	// PartKindSynthesis: QA merges the parts' reviews into the one review.
	PartKindSynthesis PartKind = "synthesis"
)

// Reviews reports whether the part reviews code itself: QA's part or the OpenCodeReview pass,
// not the synthesis that merges them.
func (k PartKind) Reviews() bool { return k == PartKindPart || k == PartKindOCR }

// PullState is a pull request's state on GitHub (pull_requests.state).
type PullState string

const (
	PullOpen   PullState = "open"
	PullClosed PullState = "closed"
	PullMerged PullState = "merged"
)

// CheckStatus is how a pull request's checks stand for one commit (pull_request_checks.status).
type CheckStatus string

const (
	CheckPassed  CheckStatus = "passed"
	CheckFailed  CheckStatus = "failed"
	CheckPending CheckStatus = "pending"
)

// FindingStatus is what people made of a finding (findings.status).
type FindingStatus string

const (
	// FindingNew: nobody decided on it yet.
	FindingNew FindingStatus = "new"
	// FindingAcknowledged: someone took it on, or said it's known.
	FindingAcknowledged FindingStatus = "acknowledged"
	// FindingResolved: it's gone from the code.
	FindingResolved FindingStatus = "resolved"
	// FindingDismissed: someone said it isn't one.
	FindingDismissed FindingStatus = "dismissed"
)

// FindingCheckStatus is how the Auditor's second look at a finding ended (finding_checks.status).
type FindingCheckStatus string

const (
	// FindingCheckChecking: the Auditor's run is queued or at work.
	FindingCheckChecking FindingCheckStatus = "checking"
	// FindingCheckResolved: the finding is gone.
	FindingCheckResolved FindingCheckStatus = "resolved"
	// FindingCheckHolds: the finding is still there.
	FindingCheckHolds FindingCheckStatus = "holds"
	// FindingCheckFailed: the run failed or submitted nothing.
	FindingCheckFailed FindingCheckStatus = "failed"
)

// DependencyStatus is where a run's request for dependencies stands (dependency_requests.status).
type DependencyStatus string

const (
	// DependencyFiles: it waits for the runner to upload the files it names.
	DependencyFiles DependencyStatus = "files"
	// DependencyChecking: the worker compares the files with the base commit.
	DependencyChecking DependencyStatus = "checking"
	// DependencyWaiting: it waits for a person.
	DependencyWaiting DependencyStatus = "waiting"
	// DependencyApproved: approved; the fetch is queued.
	DependencyApproved DependencyStatus = "approved"
	// DependencyFetching: the fetch sandbox runs the command.
	DependencyFetching DependencyStatus = "fetching"
	// DependencyReady: the result waits on the worker that keeps it.
	DependencyReady DependencyStatus = "ready"
	// DependencyDelivered: the run unpacked it.
	DependencyDelivered DependencyStatus = "delivered"
	// DependencyFailed: checking or fetching failed.
	DependencyFailed DependencyStatus = "failed"
	// DependencyRejected: a person said no.
	DependencyRejected DependencyStatus = "rejected"
	// DependencySkipped: a repeat that would need a person.
	DependencySkipped DependencyStatus = "skipped"
	// DependencyCancelled: the run ended before the files came, or a person sent its task back
	// to the Engineer before anyone decided the request (D136).
	DependencyCancelled DependencyStatus = "cancelled"
	// DependencyReplaced: an approved command covers its files (D120).
	DependencyReplaced DependencyStatus = "replaced"
)
