package runs

import (
	"time"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
)

// Pull requests as people see them, shared by the reviews QA does of them and the tickets whose
// changes become them.

// PullRequest is a pull request on GitHub that Zunft knows.
type PullRequest struct {
	ID         uuid.UUID `json:"id"`
	Number     int       `json:"number"`
	URL        string    `json:"url"`
	Title      string    `json:"title"`
	HeadBranch string    `json:"headBranch"`
	BaseBranch string    `json:"baseBranch"`
	HeadSHA    string    `json:"headSha"`
	State      string    `json:"state" enum:"open,closed,merged"`
	Draft      bool      `json:"draft"`
	Author     string    `json:"author" doc:"The GitHub user who opened it"`
	UpdatedAt  time.Time `json:"updatedAt"`
	// ApprovedBy is the GitHub login of a person whose approval stands, as the webhooks tell;
	// AutoPushes how many fixes Zunft pushed without an ack because of one (D98).
	ApprovedBy string `json:"approvedBy"`
	AutoPushes int    `json:"autoPushes"`
	// Checks is what CI said last, for Zunft's own pull requests.
	Checks *Checks `json:"checks"`
}

// PullRequestFrom is a pull request without its checks.
func PullRequestFrom(p dbq.PullRequest) PullRequest {
	return PullRequest{
		ID: p.ID, Number: int(p.Number), URL: p.Url, Title: p.Title, HeadBranch: p.HeadBranch, BaseBranch: p.BaseBranch,
		HeadSHA: p.HeadSha, State: p.State, Draft: p.Draft, Author: p.Author, UpdatedAt: p.UpdatedAt,
		ApprovedBy: p.ApprovedBy, AutoPushes: int(p.AutoPushes),
	}
}

// Checks is what CI said about a pull request at a commit.
type Checks struct {
	ID       uuid.UUID      `json:"id"`
	HeadSHA  string         `json:"headSha"`
	Status   string         `json:"status" enum:"passed,failed"`
	Failures []CheckFailure `json:"failures"`
	// Pending names the commit statuses that hadn't reported when Zunft recorded the failure: one
	// can stay pending for as long as it waits for people (D126).
	Pending []string `json:"pending" doc:"Commit statuses that hadn't reported when the failure was recorded"`
	// RunID is the Engineer's follow-up fix, if one started; Note says why none did.
	RunID     *uuid.UUID `json:"runId"`
	Note      string     `json:"note"`
	CreatedAt time.Time  `json:"createdAt"`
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
