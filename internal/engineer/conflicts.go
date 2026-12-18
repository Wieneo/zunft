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
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// A task's pull request can stop being mergeable when the default branch moves (D133). The
// worker's conflicts sweep notes the files that get in the way; here the Engineer rebases the
// branch onto the current default branch and resolves them. One run per conflict, started for
// nobody (D97, D95): the change it makes goes through the checks and the ack like any other.

// ConflictActor is the one who starts the rebase of a branch that can't be merged.
var ConflictActor = core.Actor{Kind: "system", ID: "conflicts", Name: "Merge conflict"}

// StartConflictFix starts the Engineer on the ticket of a pull request that can't be merged: to
// rebase the branch onto the repository's current default branch and resolve what's in the way
// (D133). One run per conflict; none while another Engineer run of the ticket is queued or
// running. why says why none started.
func (s *Service) StartConflictFix(ctx context.Context, conflictID uuid.UUID) (*runs.Run, string, error) {
	if !s.runs.RoleOn(runs.RoleEngineer) {
		return nil, "The Engineer is switched off.", nil
	}
	var out *runs.Run
	note := ""
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		c, err := q.LockPullRequestConflict(ctx, conflictID)
		if err != nil {
			return core.NotFound(err)
		}
		if !c.Conflicts || c.RunID != nil {
			return nil
		}
		pr, err := q.GetPullRequest(ctx, c.PullRequestID)
		if err != nil {
			return err
		}
		// Moved on (merged, closed, a newer head), or a branch Zunft doesn't push over.
		if pr.State != enum.PullOpen || pr.WorkItemID == nil || pr.HeadSha != c.HeadSha || !strings.HasPrefix(pr.HeadBranch, "zunft/") {
			note = "The pull request moved on, or the branch isn't Zunft's; the rebase is left."
			return q.SetPullRequestConflictNote(ctx, dbq.SetPullRequestConflictNoteParams{ID: c.ID, Note: note})
		}
		wi, err := q.GetWorkItem(ctx, *pr.WorkItemID)
		if err != nil {
			return err
		}
		// A rebase runs on the ticket's own repository; a pull request in another one, from
		// before a task changed one repository only (D112), waits for people.
		if pr.RepoID != wi.RepoID {
			note = "The pull request is in another repository than the task's; the Engineer rebases only the task's own."
			return q.SetPullRequestConflictNote(ctx, dbq.SetPullRequestConflictNoteParams{ID: c.ID, Note: note})
		}
		if latest, err := q.RunsForWorkItem(ctx, &wi.ID); err == nil && len(latest) > 0 && (latest[0].Status == enum.RunQueued || latest[0].Status == enum.RunRunning) {
			note = "The Engineer was already working on the task."
			return q.SetPullRequestConflictNote(ctx, dbq.SetPullRequestConflictNoteParams{ID: c.ID, Note: note})
		}
		r, err := s.queueEngineer(ctx, tx, q, nil, ConflictActor, wi, enum.RunConflict, nil)
		if err != nil {
			return err
		}
		out = &r
		return q.SetPullRequestConflictRun(ctx, dbq.SetPullRequestConflictRunParams{ID: c.ID, RunID: &r.ID})
	})
	return out, note, err
}

// conflictBriefing is the briefing's list of the files that stand between the branch and the
// default branch (D133), one per line.
func conflictBriefing(c dbq.PullRequestConflict) string {
	var files []string
	_ = json.Unmarshal(c.Files, &files)
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	return strings.TrimRight(b.String(), "\n")
}

// pullConflicts is whether a pull request's head still merges into the default branch as of
// Zunft's last look (D133): the files in the way, and the Engineer's rebase if one started.
// Nothing where no look found a conflict yet.
func (s *Service) pullConflicts(ctx context.Context, pullID uuid.UUID) ([]string, *uuid.UUID, error) {
	c, err := s.q.LatestPullRequestConflict(ctx, pullID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !c.Conflicts {
		return []string{}, nil, nil
	}
	var files []string
	_ = json.Unmarshal(c.Files, &files)
	return files, c.RunID, nil
}
