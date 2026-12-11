package worker

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/compactor"
)

// CompactorSweepArgs starts checks of open findings against related repositories (D90), and ends
// checks whose run ended without the worker recording them.
type CompactorSweepArgs struct{}

func (CompactorSweepArgs) Kind() string { return "compactor_sweep" }

// One sweep at a time: when a Compactor run ends, the next check starts at once.
func (CompactorSweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type compactorSweepWorker struct {
	river.WorkerDefaults[CompactorSweepArgs]
	compactor *compactor.Service
	log       *slog.Logger
}

func (w *compactorSweepWorker) Work(ctx context.Context, _ *river.Job[CompactorSweepArgs]) error {
	if w.compactor == nil {
		return nil
	}
	n, err := w.compactor.Sweep(ctx)
	if n > 0 {
		w.log.Info("compactor: started", "count", n)
	}
	return err
}
