package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// CI on Zunft's own pull requests (step 5b): what the checks said at a commit, and the
// Engineer's follow-up fix when they failed on the commit Zunft pushed.

// Checks is what CI said about a pull request at a commit.
type Checks struct {
	ID       uuid.UUID      `json:"id"`
	HeadSHA  string         `json:"headSha"`
	Status   string         `json:"status" enum:"passed,failed"`
	Failures []CheckFailure `json:"failures"`
	// RunID is the Engineer's follow-up fix, if one started; Note says why none did.
	RunID     *uuid.UUID `json:"runId"`
	Note      string     `json:"note"`
	CreatedAt time.Time  `json:"createdAt"`
}

// CheckFailure is a failed check: its name, how it ended, where to see it, and the end of its log
// (or the check's own summary, for checks that aren't GitHub Actions).
type CheckFailure struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
	Summary    string `json:"summary"`
	Log        string `json:"log"`
}

func checksFrom(c dbq.PullRequestCheck) Checks {
	out := Checks{ID: c.ID, HeadSHA: c.HeadSha, Status: c.Status, RunID: c.RunID, Note: c.Note, CreatedAt: c.CreatedAt, Failures: []CheckFailure{}}
	_ = json.Unmarshal(c.Failures, &out.Failures)
	return out
}

// RecordChecks stores what CI said about a pull request at a commit, once per commit; the second
// call returns the first record and false.
func (s *Service) RecordChecks(ctx context.Context, pullID uuid.UUID, sha string, failures []CheckFailure, note string) (Checks, bool, error) {
	status := "passed"
	if len(failures) > 0 {
		status = "failed"
	}
	if failures == nil {
		failures = []CheckFailure{}
	}
	raw, _ := json.Marshal(failures)
	c, err := s.q.InsertPullRequestCheck(ctx, dbq.InsertPullRequestCheckParams{
		PullRequestID: pullID, HeadSha: sha, Status: status, Failures: raw, Note: note,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Checks{}, false, nil
	}
	return checksFrom(c), err == nil, err
}

// StartChecksFix starts the Engineer on the ticket of a pull request whose checks failed, on top
// of the commit that failed. One run per failed commit; none while another Engineer run of the
// ticket is queued or running.
func (s *Service) StartChecksFix(ctx context.Context, checksID uuid.UUID) (*Run, string, error) {
	if !s.RoleOn(RoleEngineer) {
		return nil, "The Engineer is switched off.", nil
	}
	var out *Run
	note := ""
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		c, err := q.LockPullRequestCheck(ctx, checksID)
		if err != nil {
			return core.NotFound(err)
		}
		if c.RunID != nil || c.Status != "failed" {
			return nil
		}
		pr, err := q.GetPullRequest(ctx, c.PullRequestID)
		if err != nil {
			return err
		}
		if pr.WorkItemID == nil {
			return errors.New("not Zunft's pull request")
		}
		wi, err := q.GetWorkItem(ctx, *pr.WorkItemID)
		if err != nil {
			return err
		}
		// A fix starts from the ticket's own repository; another repository's pull request from
		// the same ticket (D92) waits for people.
		if pr.RepoID != wi.RepoID {
			note = "The pull request is in another repository than the task's; the Engineer fixes checks only in the task's own."
			return q.SetPullRequestCheckNote(ctx, dbq.SetPullRequestCheckNoteParams{ID: c.ID, Note: note})
		}
		if latest, err := q.RunsForWorkItem(ctx, &wi.ID); err == nil && len(latest) > 0 && (latest[0].Status == "queued" || latest[0].Status == "running") {
			note = "The Engineer was already working on the task."
			return q.SetPullRequestCheckNote(ctx, dbq.SetPullRequestCheckNoteParams{ID: c.ID, Note: note})
		}
		r, err := s.QueueEngineer(ctx, tx, q, nil, core.GitHubActor(), wi)
		if err != nil {
			return err
		}
		out = &r
		return q.SetPullRequestCheckRun(ctx, dbq.SetPullRequestCheckRunParams{ID: c.ID, RunID: &r.ID})
	})
	return out, note, err
}

// checksBriefing is the briefing's part about failed checks, for a follow-up fix's run.
func checksBriefing(c Checks, pr dbq.PullRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Pull request #%d, at %s:\n", pr.Number, short(c.HeadSHA))
	for _, f := range c.Failures {
		fmt.Fprintf(&b, "\n### %s (%s)\n", f.Name, f.Conclusion)
		if f.Summary != "" {
			b.WriteString("\n" + strings.TrimSpace(f.Summary) + "\n")
		}
		if f.Log != "" {
			b.WriteString("\nThe end of its log:\n\n```\n" + strings.TrimSpace(f.Log) + "\n```\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// pullChecks is the pull request's latest checks, for the ticket's page.
func (s *Service) pullChecks(ctx context.Context, pullID uuid.UUID) (*Checks, error) {
	c, err := s.q.LatestPullRequestCheck(ctx, pullID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := checksFrom(c)
	return &out, nil
}
