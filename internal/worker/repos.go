package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// RepoSyncArgs fetches repositories into the repo cache: one, or all of them (no ID).
type RepoSyncArgs struct {
	RepoID uuid.UUID `json:"repoId,omitzero"`
}

func (RepoSyncArgs) Kind() string { return "repo_sync" }

func (RepoSyncArgs) InsertOpts() river.InsertOpts {
	// One at a time per repository; a sync for all waits for the one before.
	return river.InsertOpts{MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

func (q RunQueue) EnqueueRepoSync(ctx context.Context, id uuid.UUID) error {
	_, err := q.Client.Insert(ctx, RepoSyncArgs{RepoID: id}, nil)
	return err
}

// AfterSync runs when a repository was fetched: catalog discovery and the repository checks.
type AfterSync func(ctx context.Context, repo runs.Repo, head string)

type repoSyncWorker struct {
	river.WorkerDefaults[RepoSyncArgs]
	runs  *runs.Service
	cache *repocache.Cache
	after AfterSync
	log   *slog.Logger
}

func (w *repoSyncWorker) Timeout(*river.Job[RepoSyncArgs]) time.Duration { return 30 * time.Minute }

func (w *repoSyncWorker) Work(ctx context.Context, job *river.Job[RepoSyncArgs]) error {
	var repos []runs.Repo
	if job.Args.RepoID != uuid.Nil {
		r, err := w.runs.Repo(ctx, job.Args.RepoID)
		if err != nil {
			return nil // removed meanwhile
		}
		repos = []runs.Repo{r}
	} else {
		var err error
		if repos, err = w.runs.ListRepos(ctx); err != nil {
			return err
		}
	}
	for _, r := range repos {
		if r.ArchivedAt != nil {
			continue // kept for its history, no longer fetched
		}
		head, err := w.cache.Sync(ctx, repocache.Repo{ID: r.ID, Remote: r.Remote, DefaultBranch: r.DefaultBranch})
		if err != nil {
			w.log.Warn("repo cache: sync failed", "repo", r.Name, "err", err)
		}
		if rerr := w.runs.RecordSync(ctx, r.ID, head, err); rerr != nil {
			return rerr
		}
		if err == nil {
			if w.after != nil {
				w.after(ctx, r, head)
			}
			w.summarySoon(ctx)
		}
	}
	return nil
}

// summarySoon starts the summary sweep now, so a repository that was just fetched and has no
// summary yet gets its first one at once instead of at the next five-minute sweep (D77). The
// sweep is unique, so fetches that end close together collapse into one.
func (w *repoSyncWorker) summarySoon(ctx context.Context) {
	c, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return // outside a River job (a test): the periodic sweep does it
	}
	if _, err := c.Insert(ctx, SummarySweepArgs{}, nil); err != nil {
		w.log.Warn("repo sync: start the summary sweep", "err", err)
	}
}
