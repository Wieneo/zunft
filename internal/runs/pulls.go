package runs

import (
	"time"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
	"zunft/internal/enum"
)

// Pull requests as people see them, shared by the reviews QA does of them and the tickets whose
// changes become them.

// PullRequest is a pull request on GitHub that Zunft knows.
type PullRequest struct {
	ID         uuid.UUID      `json:"id"`
	Number     int            `json:"number"`
	URL        string         `json:"url"`
	Title      string         `json:"title"`
	HeadBranch string         `json:"headBranch"`
	BaseBranch string         `json:"baseBranch"`
	HeadSHA    string         `json:"headSha"`
	State      enum.PullState `json:"state" enum:"open,closed,merged"`
	Draft      bool           `json:"draft"`
	Author     string         `json:"author" doc:"The GitHub user who opened it"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	// ApprovedBy is the GitHub login of a person whose approval stands, as the webhooks tell.
	// AutoPushes is how many times Zunft pushed onto it without an ack: fixes for its failing
	// checks and rebases of its branch, of the few it makes on its own (D140).
	ApprovedBy string `json:"approvedBy"`
	AutoPushes int    `json:"autoPushes" doc:"How many pushes Zunft made onto the pull request without an ack, of at most 3 (D140)"`
	// Checks is what CI said last, for Zunft's own pull requests.
	Checks *Checks `json:"checks"`
	// Conflicts is which files a merge into the base stands on, for Zunft's own pull requests:
	// empty while the head still merges into the repository's default branch (D133).
	Conflicts []string `json:"conflicts"`
	// ConflictRun is the Engineer's rebase of the branch, if one started (D133).
	ConflictRun *uuid.UUID `json:"conflictRun"`
}

// PullRequestFrom is a pull request without its checks and conflicts (which are read for the
// task, D133).
func PullRequestFrom(p dbq.PullRequest) PullRequest {
	return PullRequest{
		ID: p.ID, Number: int(p.Number), URL: p.Url, Title: p.Title, HeadBranch: p.HeadBranch, BaseBranch: p.BaseBranch,
		HeadSHA: p.HeadSha, State: p.State, Draft: p.Draft, Author: p.Author, UpdatedAt: p.UpdatedAt,
		ApprovedBy: p.ApprovedBy, AutoPushes: int(p.AutoPushes),
		Conflicts: []string{},
	}
}

// Checks is what CI says about a pull request at a commit, as of Zunft's last look: it looks
// again and again while the pull request is open, so a check that is run again or fails late
// shows (D127).
type Checks struct {
	ID      uuid.UUID `json:"id"`
	HeadSHA string    `json:"headSha"`
	// Status: failed, some check failed; pending, none failed and some commit statuses haven't
	// reported; passed, all are in and none failed.
	Status enum.CheckStatus `json:"status" enum:"passed,failed,pending" doc:"failed: a check failed. pending: none failed, some commit statuses haven't reported. passed: all are in, none failed"`
	// Failures is what failed; with another status, what had failed before the checks were run
	// again.
	Failures []CheckFailure `json:"failures" doc:"What failed; when the status isn't failed, what had failed before the checks were run again"`
	// Pending names the commit statuses that haven't reported: one can stay pending for as long
	// as it waits for people (D126), so nothing waits for them.
	Pending []string `json:"pending" doc:"Commit statuses that haven't reported"`
	// RunID is the Engineer's follow-up fix, if one started; Note says why none did.
	RunID     *uuid.UUID `json:"runId"`
	Note      string     `json:"note"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt" doc:"When the checks last changed, as far as Zunft saw"`
}

// CheckFailure is a failed check: its name, how it ended, where to see it, and the end of its log
// (or the check's own summary, for checks that aren't GitHub Actions; a commit status has only
// its line of description).
type CheckFailure struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
	Summary    string `json:"summary"`
	Log        string `json:"log"`
}
