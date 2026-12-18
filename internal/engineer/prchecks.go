package engineer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// CI on Zunft's own pull requests (step 5b): what the checks said at a commit, and the
// Engineer's follow-up fix when they failed on the commit Zunft pushed.

func checksFrom(c dbq.PullRequestCheck) runs.Checks {
	out := runs.Checks{ID: c.ID, HeadSHA: c.HeadSha, Status: c.Status, RunID: c.RunID, Note: c.Note, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, Failures: []runs.CheckFailure{}, Pending: c.Pending}
	_ = json.Unmarshal(c.Failures, &out.Failures)
	if out.Pending == nil {
		out.Pending = []string{}
	}
	return out
}

// ChecksAt is what Zunft knows of a pull request's checks at a commit, nil if nothing yet.
func (s *Service) ChecksAt(ctx context.Context, pullID uuid.UUID, sha string) (*runs.Checks, error) {
	c, err := s.q.PullRequestCheckAt(ctx, dbq.PullRequestCheckAtParams{PullRequestID: pullID, HeadSha: sha})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := checksFrom(c)
	return &out, nil
}

// RecordChecks stores what CI says about a pull request at a commit now, over what it said
// before (D127): failed with what failed, pending while none failed and the named commit
// statuses haven't reported, else passed. What failed before stays in the record when nothing
// fails any more. It returns the record and what it was before, nil for a first one; when
// nothing changed, nothing is written.
//
// When a failure is gone, because its check was run again, so is the reason for the Engineer's
// fix: a run of it that hasn't ended is stopped, and the commit may get a new fix if it fails
// again. A fix that is finished stays, for a person to decide on.
func (s *Service) RecordChecks(ctx context.Context, pullID uuid.UUID, sha string, failures []runs.CheckFailure, pending []string) (runs.Checks, *runs.Checks, error) {
	status := enum.CheckPassed
	switch {
	case len(failures) > 0:
		status = enum.CheckFailed
	case len(pending) > 0:
		status = enum.CheckPending
	}
	if pending == nil {
		pending = []string{}
	}
	var now runs.Checks
	var before *runs.Checks
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		prev, err := q.PullRequestCheckAt(ctx, dbq.PullRequestCheckAtParams{PullRequestID: pullID, HeadSha: sha})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			p := checksFrom(prev)
			before = &p
			// What failed before the checks were run again stays to be seen.
			if status != enum.CheckFailed {
				failures = p.Failures
			}
			if p.Status == status && slices.Equal(p.Pending, pending) && slices.Equal(p.Failures, failures) {
				now = p
				return nil
			}
		}
		if failures == nil {
			failures = []runs.CheckFailure{}
		}
		raw, _ := json.Marshal(failures)
		c, err := q.UpsertPullRequestCheck(ctx, dbq.UpsertPullRequestCheckParams{PullRequestID: pullID, HeadSha: sha, Status: status, Failures: raw, Pending: pending})
		if err != nil {
			return err
		}
		now = checksFrom(c)
		if before == nil || before.Status != enum.CheckFailed || status == enum.CheckFailed {
			return nil
		}
		stopped, err := s.stopChecksFix(ctx, tx, q, c)
		if err != nil {
			return err
		}
		if stopped {
			now.RunID = nil
		}
		now.Note = ""
		return q.ClearPullRequestCheckFix(ctx, dbq.ClearPullRequestCheckFixParams{ID: c.ID, KeepRun: !stopped})
	})
	return now, before, err
}

// stopChecksFix stops the Engineer's fix for checks that don't fail any more, if its run hasn't
// ended: the run the failure started, or one that continues it (after QA asked for changes, or
// an engineer answered its question). true: the fix is gone, with nothing of it left to push.
func (s *Service) stopChecksFix(ctx context.Context, tx pgx.Tx, q *dbq.Queries, c dbq.PullRequestCheck) (bool, error) {
	if c.RunID == nil {
		return false, nil
	}
	pr, err := q.GetPullRequest(ctx, c.PullRequestID)
	if err != nil || pr.WorkItemID == nil {
		return false, err
	}
	latest, err := q.RunsForWorkItem(ctx, pr.WorkItemID)
	if err != nil || len(latest) == 0 || (latest[0].Status != enum.RunQueued && latest[0].Status != enum.RunRunning) {
		return false, err
	}
	// Is the run that is going part of this fix?
	byID := map[uuid.UUID]dbq.Run{}
	for _, r := range latest {
		byID[r.ID] = r
	}
	part := false
	for r, ok := latest[0], true; ok && !part; {
		part = r.ID == *c.RunID
		if r.ContinuesRunID == nil {
			break
		}
		r, ok = byID[*r.ContinuesRunID]
	}
	if !part {
		return false, nil
	}
	why := fmt.Sprintf("Stopped: the checks of pull request #%d that it was to fix don't fail any more.", pr.Number)
	if _, err := s.runs.Stop(ctx, tx, core.GitHubActor(), latest[0].ID, why); err != nil {
		return false, err
	}
	// Only a fix whose first run was stopped left nothing: one that continues has a change.
	return latest[0].ID == *c.RunID, nil
}

// NoteChecks says on a failed record why no fix starts for it.
func (s *Service) NoteChecks(ctx context.Context, checksID uuid.UUID, note string) error {
	return s.q.SetPullRequestCheckNote(ctx, dbq.SetPullRequestCheckNoteParams{ID: checksID, Note: note})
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
		if c.RunID != nil || c.Status != enum.CheckFailed {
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
		if latest, err := q.RunsForWorkItem(ctx, &wi.ID); err == nil && len(latest) > 0 && (latest[0].Status == enum.RunQueued || latest[0].Status == enum.RunRunning) {
			note = "The Engineer was already working on the task."
			return q.SetPullRequestCheckNote(ctx, dbq.SetPullRequestCheckNoteParams{ID: c.ID, Note: note})
		}
		r, err := s.queueEngineer(ctx, tx, q, nil, core.GitHubActor(), wi, enum.RunChecks, nil)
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
