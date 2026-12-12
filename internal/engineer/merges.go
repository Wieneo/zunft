package engineer

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// A change pushed as a branch, without a pull request, isn't on the default branch until someone
// merges it (D111). Its task waits for that: after each fetch of the repository the worker looks
// on the default branch for the pushed commits, or for their changes where a squash or a rebase
// made new commits of them. A person can say it was merged where neither shows: the same lines
// changed again since, or the repo cache never got the branch.

// Landing is where one part of a pushed change has to arrive.
type Landing struct {
	RepoID        uuid.UUID
	DefaultBranch string
	Commit        string
}

// SeeMerges looks at the changes pushed as branches to a repository that was just fetched, and
// notes those whose every part is on its repository's default branch now: onDefault says so for
// one part, from the repo cache. It returns how many it noted.
func (s *Service) SeeMerges(ctx context.Context, repoID uuid.UUID, onDefault func(context.Context, Landing) bool) (int, error) {
	ids, err := s.q.PushedUnmerged(ctx, repoID)
	if err != nil {
		return 0, err
	}
	seen := 0
	for _, id := range ids {
		parts, err := s.q.ChangeSetLandings(ctx, id)
		if err != nil {
			return seen, err
		}
		landed := len(parts) > 0
		for _, p := range parts {
			if !onDefault(ctx, Landing{RepoID: p.RepoID, DefaultBranch: p.DefaultBranch, Commit: p.HeadSha}) {
				landed = false
				break
			}
		}
		if !landed {
			continue
		}
		n, err := s.q.MarkChangeSetMerged(ctx, id)
		if err != nil {
			return seen, err
		}
		seen += int(n)
	}
	return seen, nil
}

// MarkMerged records a person's word that the task's pushed change was merged: for a merge
// Zunft can't recognise after a fetch.
func (s *Service) MarkMerged(ctx context.Context, by core.User, id uuid.UUID) (WorkItem, error) {
	if _, err := s.WorkItem(ctx, id); err != nil {
		return WorkItem{}, err
	}
	err := dbq.InTx(ctx, s.pool, func(_ pgx.Tx, q *dbq.Queries) error {
		n, err := q.MarkPushedMerged(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.Invalid("The task has no pushed change that waits for a merge.")
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "work_item.merged", id.String(), nil)
	})
	if err != nil {
		return WorkItem{}, err
	}
	return s.WorkItem(ctx, id)
}
