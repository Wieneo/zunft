package worker

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/engineer"
)

// DependentsSweepArgs starts the Engineers on the plan's tickets whose dependency's change is
// checked by now (D144). The change set's check starts one at once; this sweep picks up the ones
// whose dependency became ready another way (a change that needed nothing, a review that moved a
// change on), and any the check worker missed.
type DependentsSweepArgs struct{}

func (DependentsSweepArgs) Kind() string { return "dependents_sweep" }

// One sweep at a time.
func (DependentsSweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type dependentsSweepWorker struct {
	river.WorkerDefaults[DependentsSweepArgs]
	engineer *engineer.Service
	log      *slog.Logger
}

func (w *dependentsSweepWorker) Work(ctx context.Context, _ *river.Job[DependentsSweepArgs]) error {
	if w.engineer == nil {
		return nil
	}
	n, err := w.engineer.StartReadyDependents(ctx)
	if n > 0 {
		w.log.Info("dependents: started ready tickets", "count", n)
	}
	return err
}
