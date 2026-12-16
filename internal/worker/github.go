package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/pulls"
)

// GitHubEventArgs handles a webhook the server stored (step 5b).
type GitHubEventArgs struct {
	ID int64 `json:"id"`
}

func (GitHubEventArgs) Kind() string { return "github_event" }

func (GitHubEventArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 5} }

func (q RunQueue) EnqueueGitHubEvent(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := q.Client.InsertTx(ctx, tx, GitHubEventArgs{ID: id}, nil)
	return err
}

type gitHubEventWorker struct {
	river.WorkerDefaults[GitHubEventArgs]
	pulls *pulls.Service
}

func (w *gitHubEventWorker) Timeout(*river.Job[GitHubEventArgs]) time.Duration {
	return 5 * time.Minute
}

func (w *gitHubEventWorker) Work(ctx context.Context, job *river.Job[GitHubEventArgs]) error {
	return w.pulls.Handle(ctx, job.Args.ID)
}

// GitHubPruneArgs deletes stored webhooks older than 30 days.
type GitHubPruneArgs struct{}

func (GitHubPruneArgs) Kind() string { return "github_prune" }

type gitHubPruneWorker struct {
	river.WorkerDefaults[GitHubPruneArgs]
	pulls *pulls.Service
	log   *slog.Logger
}

func (w *gitHubPruneWorker) Work(ctx context.Context, _ *river.Job[GitHubPruneArgs]) error {
	n, err := w.pulls.Prune(ctx)
	if n > 0 {
		w.log.Info("github: pruned old events", "deleted", n)
	}
	return err
}

// PullChecksArgs looks at the checks of one of Zunft's pull requests at a commit, a minute after
// one finished, and again while it waits for others, for up to three hours (step 5b).
type PullChecksArgs struct {
	PullID uuid.UUID `json:"pullId"`
	SHA    string    `json:"sha"`
}

func (PullChecksArgs) Kind() string { return "pull_checks" }

// One waiting look per pull request and commit: more finished checks don't add any.
func (PullChecksArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateScheduled, rivertype.JobStateRetryable,
	}}}
}

func (q RunQueue) EnqueuePullChecks(ctx context.Context, pullID uuid.UUID, sha string) error {
	_, err := q.Client.Insert(ctx, PullChecksArgs{PullID: pullID, SHA: sha}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Minute)})
	return err
}

type pullChecksWorker struct {
	river.WorkerDefaults[PullChecksArgs]
	pulls *pulls.Service
}

func (w *pullChecksWorker) Timeout(*river.Job[PullChecksArgs]) time.Duration { return 5 * time.Minute }

func (w *pullChecksWorker) Work(ctx context.Context, job *river.Job[PullChecksArgs]) error {
	waited := time.Since(job.CreatedAt)
	again, err := w.pulls.Checks(ctx, job.Args.PullID, job.Args.SHA, waited)
	if err != nil || again == 0 || waited > 3*time.Hour {
		return err // done, failed, or CI took too long to finish
	}
	return river.JobSnooze(again)
}
