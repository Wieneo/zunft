package worker

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/fixer"
)

// FixSweepArgs starts an automatic fix when the model has room (D95).
type FixSweepArgs struct{}

func (FixSweepArgs) Kind() string { return "fix_sweep" }

// EnqueueFixSweep starts a sweep soon: the reset runs it so fresh cases appear at once, not
// only when the periodic job's turn comes.
func (q RunQueue) EnqueueFixSweep(ctx context.Context) error {
	_, err := q.Client.Insert(ctx, FixSweepArgs{}, nil)
	return err
}

// One sweep at a time: when an Engineer run ends, the next fix may start at once.
func (FixSweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type fixSweepWorker struct {
	river.WorkerDefaults[FixSweepArgs]
	fixer *fixer.Service
	log   *slog.Logger
}

func (w *fixSweepWorker) Work(ctx context.Context, _ *river.Job[FixSweepArgs]) error {
	if w.fixer == nil {
		return nil
	}
	_, err := w.fixer.Sweep(ctx)
	return err
}
