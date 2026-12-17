package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/sources"
)

// SourceSyncArgs lists a source's repositories (sources), or every source's when SourceID is
// empty, and brings Zunft's repositories in step.
type SourceSyncArgs struct {
	SourceID uuid.UUID `json:"sourceId,omitzero"`
}

func (SourceSyncArgs) Kind() string { return "source_sync" }

func (SourceSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 3, UniqueOpts: river.UniqueOpts{
		ByArgs:  true,
		ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled},
	}}
}

func (q RunQueue) EnqueueSourceSync(ctx context.Context, id uuid.UUID) error {
	_, err := q.Client.Insert(ctx, SourceSyncArgs{SourceID: id}, nil)
	return err
}

// AppSyncArgs lists the GitHub App's installations, for Settings (D128).
type AppSyncArgs struct{}

func (AppSyncArgs) Kind() string { return "app_sync" }

func (AppSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 3, UniqueOpts: river.UniqueOpts{
		ByArgs:  true,
		ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled},
	}}
}

func (q RunQueue) EnqueueAppSync(ctx context.Context) error {
	_, err := q.Client.Insert(ctx, AppSyncArgs{}, nil)
	return err
}

type sourceSyncWorker struct {
	river.WorkerDefaults[SourceSyncArgs]
	sources *sources.Service
	log     *slog.Logger
}

func (w *sourceSyncWorker) Timeout(*river.Job[SourceSyncArgs]) time.Duration { return 10 * time.Minute }

func (w *sourceSyncWorker) Work(ctx context.Context, job *river.Job[SourceSyncArgs]) error {
	// The App's installations first, on every listing: Settings' GitHub App card stays current,
	// and the following listings use what it fetched (D128).
	if err := w.sources.SyncApp(ctx); err != nil {
		w.log.Warn("source: list the GitHub App's installations", "err", err)
	}
	ids := []uuid.UUID{job.Args.SourceID}
	if job.Args.SourceID == uuid.Nil {
		var err error
		if ids, err = w.sources.SourceIDs(ctx); err != nil {
			return err
		}
	}
	for _, id := range ids {
		res, err := w.sources.Sync(ctx, id)
		if err != nil {
			// Recorded on the source for the UI; the next listing tries again.
			w.log.Warn("source: listing failed", "source", id, "err", err)
			continue
		}
		if res != (sources.Result{}) {
			w.log.Info("source: listed", "source", id, "added", res.Added, "updated", res.Updated, "archived", res.Archived)
		}
	}
	return nil
}

// appSyncWorker lists the GitHub App's installations on demand (Settings, D128); its outcome is
// recorded on the App's card, so a failure here doesn't take the job down for good.
type appSyncWorker struct {
	river.WorkerDefaults[AppSyncArgs]
	sources *sources.Service
	log     *slog.Logger
}

func (w *appSyncWorker) Work(ctx context.Context, _ *river.Job[AppSyncArgs]) error {
	return w.sources.SyncApp(ctx)
}
