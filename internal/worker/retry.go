package worker

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/engineer"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// RetrySweepArgs starts failed reviews and Engineer runs again (D86). Audits and summaries are
// retried by their own sweeps.
type RetrySweepArgs struct{}

func (RetrySweepArgs) Kind() string { return "retry_sweep" }

// One sweep at a time, so a failed run is started again once.
func (RetrySweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type retrySweepWorker struct {
	river.WorkerDefaults[RetrySweepArgs]
	runs     *runs.Service
	qa       *qa.Service
	engineer *engineer.Service
	retry    runs.Retry
	log      *slog.Logger
}

func (w *retrySweepWorker) Work(ctx context.Context, _ *river.Job[RetrySweepArgs]) error {
	reviews, err := w.qa.RetryReviews(ctx, w.retry)
	if err != nil {
		return err
	}
	tickets, err := w.engineer.RetryTickets(ctx, w.retry)
	if n := reviews + tickets; n > 0 {
		w.log.Info("failed runs started again", "count", n)
	}
	return err
}
