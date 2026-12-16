package engineer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// CI on Zunft's own pull requests (step 5b): what the checks said at a commit, and the
// Engineer's follow-up fix when they failed on the commit Zunft pushed.

func checksFrom(c dbq.PullRequestCheck) runs.Checks {
	out := runs.Checks{ID: c.ID, HeadSHA: c.HeadSha, Status: c.Status, RunID: c.RunID, Note: c.Note, CreatedAt: c.CreatedAt, Failures: []runs.CheckFailure{}, Pending: c.Pending}
	_ = json.Unmarshal(c.Failures, &out.Failures)
	if out.Pending == nil {
		out.Pending = []string{}
	}
	return out
}

// RecordChecks stores what CI said about a pull request at a commit, once per commit; the second
// call returns the first record and false. pending names the commit statuses a failure was
// recorded without.
func (s *Service) RecordChecks(ctx context.Context, pullID uuid.UUID, sha string, failures []runs.CheckFailure, pending []string, note string) (runs.Checks, bool, error) {
	status := "passed"
	if len(failures) > 0 {
		status = "failed"
	}
	if failures == nil {
		failures = []runs.CheckFailure{}
	}
	if pending == nil {
		pending = []string{}
	}
	raw, _ := json.Marshal(failures)
	c, err := s.q.InsertPullRequestCheck(ctx, dbq.InsertPullRequestCheckParams{
		PullRequestID: pullID, HeadSha: sha, Status: status, Failures: raw, Pending: pending, Note: note,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return runs.Checks{}, false, nil
	}
	return checksFrom(c), err == nil, err
}

// StartChecksFix starts the Engineer on the ticket of a pull request whose checks failed, on top
// of the commit that failed. One run per failed commit; none while another Engineer run of the
// ticket is queued or running.
func (s *Service) StartChecksFix(ctx context.Context, checksID uuid.UUID) (*runs.Run, string, error) {
	if !s.runs.RoleOn(runs.RoleEngineer) {
		return nil, "The Engineer is switched off.", nil
	}
	var out *runs.Run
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
		// A fix starts from the ticket's own repository; a pull request in another one, from
		// before a task changed one repository only (D112), waits for people.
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
func checksBriefing(c runs.Checks, pr dbq.PullRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Pull request #%d, at %s:\n", pr.Number, short(c.HeadSHA))
	for _, f := range c.Failures {
		fmt.Fprintf(&b, "\n### %s (%s)\n", f.Name, f.Conclusion)
		if f.Summary != "" {
			b.WriteString("\n" + strings.TrimSpace(f.Summary) + "\n")
		}
		if f.Log != "" {
			b.WriteString("\nThe end of its log:\n\n```\n" + strings.TrimSpace(f.Log) + "\n```\n")
		} else {
			// A commit status has no log, and other Apps' check runs none Zunft can read.
			b.WriteString("\nNo log came with it. Find out what this check runs (the repository's CI configuration, its Makefile) and run that yourself to see what fails.\n")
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
func (s *Service) pullChecks(ctx context.Context, pullID uuid.UUID) (*runs.Checks, error) {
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
