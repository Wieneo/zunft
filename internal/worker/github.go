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

// PullChecksArgs looks at the checks of a task's pull request at a commit: a minute after GitHub
// reported that one finished, and whenever the sweep finds it due (step 5b, D127).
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
	return w.pulls.Checks(ctx, job.Args.PullID, job.Args.SHA)
}

// PullChecksSweepArgs has the checks looked at of every open pull request of a task that is due:
// often on a fresh commit, seldom on one that has been quiet for long (D127).
type PullChecksSweepArgs struct{}

func (PullChecksSweepArgs) Kind() string { return "pull_checks_sweep" }

type pullChecksSweepWorker struct {
	river.WorkerDefaults[PullChecksSweepArgs]
	pulls *pulls.Service
}

func (w *pullChecksSweepWorker) Work(ctx context.Context, _ *river.Job[PullChecksSweepArgs]) error {
	// The same minute sees to QA's reviews of people's pull requests: new commits are reviewed,
	// and the review on GitHub says where that stands (D146).
	if err := w.pulls.Reviews(ctx); err != nil {
		return err
	}
	due, err := w.pulls.Due(ctx, time.Now())
	if err != nil {
		return err
	}
	if len(due) == 0 {
		return nil
	}
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	for _, l := range due {
		if _, err := client.Insert(ctx, PullChecksArgs{PullID: l.PullID, SHA: l.SHA}, nil); err != nil {
			return err
		}
	}
	return nil
}

// PullConflictsSweepArgs has the open pull requests of tasks merged into their repositories'
// default branches once a minute: a branch that can't merge any more starts the Engineer's
// rebase of it (D133).
type PullConflictsSweepArgs struct{}

func (PullConflictsSweepArgs) Kind() string { return "pull_conflicts_sweep" }

type pullConflictsSweepWorker struct {
	river.WorkerDefaults[PullConflictsSweepArgs]
	pulls *pulls.Service
}

func (w *pullConflictsSweepWorker) Work(ctx context.Context, _ *river.Job[PullConflictsSweepArgs]) error {
	return w.pulls.Conflicts(ctx)
}
