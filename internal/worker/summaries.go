package worker

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/indexer"
)

// SummarySweepArgs starts Indexer runs for repositories without a current summary (D77), and
// ends summaries whose run ended without one.
type SummarySweepArgs struct{}

func (SummarySweepArgs) Kind() string { return "summary_sweep" }

// One sweep at a time: when an Indexer run ends, the next summary starts at once, and the
// periodic sweep doesn't pile up behind it.
func (SummarySweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type summarySweepWorker struct {
	river.WorkerDefaults[SummarySweepArgs]
	indexer *indexer.Service
	limits  indexer.SummaryLimits
	log     *slog.Logger
}

func (w *summarySweepWorker) Work(ctx context.Context, _ *river.Job[SummarySweepArgs]) error {
	if n, err := w.indexer.FailOrphanedSummaries(ctx); err != nil {
		return err
	} else if n > 0 {
		w.log.Info("summaries: ended without a run", "count", n)
	}
	n, err := w.indexer.StartSummaries(ctx, w.limits)
	if n > 0 {
		w.log.Info("summaries: started", "count", n)
	}
	return err
}
