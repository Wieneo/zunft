package worker

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"zunft/internal/audit"
	"zunft/internal/engineer"
	"zunft/internal/indexer"
	"zunft/internal/outbox"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// RunEndedArgs does what follows a run's end: recording what it reported, and moving on what
// waited for it. Whatever ends a run queues this in the same transaction (runs.Enqueuer): the
// worker when the run's sandbox is done, the server when someone cancels it, the sweep that ends
// runs past their deadline. So it happens for every run, also when the worker that watched it
// died right after; and River tries it again when a step fails.
type RunEndedArgs struct {
	RunID uuid.UUID `json:"runId"`
}

func (RunEndedArgs) Kind() string { return "run_ended" }

// Ten attempts over about four hours, with River's growing pauses. After that, the sweeps of
// each kind of work end what's still open (an audit or summary without its run, and so on).
func (RunEndedArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 10} }

func (q RunQueue) EnqueueRunEnded(ctx context.Context, tx pgx.Tx, runID uuid.UUID) error {
	_, err := q.Client.InsertTx(ctx, tx, RunEndedArgs{RunID: runID}, nil)
	return err
}

// followUp is one step after a run ended. It may run more than once for a run, so it leaves
// alone what it did already.
type followUp func(ctx context.Context, run runs.Run) error

type runEndedWorker struct {
	river.WorkerDefaults[RunEndedArgs]
	runs     *runs.Service
	qa       *qa.Service
	engineer *engineer.Service
	indexer  *indexer.Service
	audit    *audit.Service
	outbox   *outbox.Service // nil: nothing is proposed
	log      *slog.Logger
	// What the repo cache is needed for comes in from outside (cmd/zunft builds them): checking
	// an audit's findings (D81), a summary's services, a Compactor's judgements (D90) and a
	// design's evidence (D103) against the code. Nil: that step is left out.
	applyAudit      ApplyAudit
	applyCatalog    func(ctx context.Context, run runs.Run) error
	applyCompaction func(ctx context.Context, run runs.Run) error
	applyDesign     func(ctx context.Context, run runs.Run) error
}

func (w *runEndedWorker) Work(ctx context.Context, job *river.Job[RunEndedArgs]) error {
	run, err := w.runs.Run(ctx, job.Args.RunID)
	if err != nil {
		return err
	}
	var errs []error
	for _, step := range w.followUps()[run.Kind()] {
		if err := step(ctx, run); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		w.log.Warn("run ended: a step failed; trying again", "run", run.ID, "kind", run.Kind(), "attempt", job.Attempt, "err", err)
		return err
	}
	return nil
}

// followUps is what follows the end of a run of each kind, in order. A test checks that every
// kind has an entry.
func (w *runEndedWorker) followUps() map[runs.Kind][]followUp {
	return map[runs.Kind][]followUp{
		// The summary failed if the run left none; its services go into the catalog; the next
		// summary starts now rather than at the next sweep.
		runs.KindSummary: {w.indexer.FinishSummary, optional(w.applyCatalog), next(SummarySweepArgs{})},
		// Zunft checks what the Auditor reported and stores the findings that hold.
		runs.KindAudit: {optional(w.applyAudit), next(AuditSweepArgs{})},
		// The check failed if the run didn't say whether the finding holds (D104).
		runs.KindFindingCheck: {w.audit.FindingCheckRunEnded},
		// Zunft checks the evidence of the Compactor's judgements and stores them.
		runs.KindCompaction: {optional(w.applyCompaction), next(CompactorSweepArgs{})},
		// Zunft checks the design's evidence, and the design waits for an engineer (D103).
		runs.KindDesign: {optional(w.applyDesign)},
		// A part of a split review moves the review on; a finished review of a pull request on
		// GitHub waits to be posted (step 5b).
		runs.KindReview: {w.advanceSplit, w.proposeReview},
		// QA reviewed one of Zunft's own changes: its push waits for the ack now, or the Engineer
		// revises it (D102).
		runs.KindChangeReview: {w.moveReviewed},
		// A change that waited for decisions on dependencies that are all in by now continues in a
		// new run (D99); and the next automatic fix may start (D95).
		runs.KindTicket: {func(ctx context.Context, run runs.Run) error {
			return w.engineer.ContinueAfterDependencies(ctx, run.ID)
		}, next(FixSweepArgs{})},
	}
}

// optional is a step that's left out when this worker wasn't given it.
func optional(step func(ctx context.Context, run runs.Run) error) followUp {
	return func(ctx context.Context, run runs.Run) error {
		if step == nil {
			return nil
		}
		return step(ctx, run)
	}
}

// next starts a sweep now, so the next piece of the same work doesn't wait for the sweep's turn.
func next(sweep river.JobArgs) followUp {
	return func(ctx context.Context, _ runs.Run) error {
		c, err := river.ClientFromContextSafely[pgx.Tx](ctx)
		if err != nil {
			return nil // outside a River job (a test): the periodic sweep does it
		}
		_, err = c.Insert(ctx, sweep, nil)
		return err
	}
}

func (w *runEndedWorker) advanceSplit(ctx context.Context, run runs.Run) error {
	if run.PartID == nil {
		return nil
	}
	split, err := w.qa.SplitOfPart(ctx, *run.PartID)
	if err != nil {
		return err
	}
	return w.qa.AdvanceSplit(ctx, split)
}

func (w *runEndedWorker) proposeReview(ctx context.Context, run runs.Run) error {
	if w.outbox == nil || run.ReviewRequestID == nil {
		return nil
	}
	_, err := w.outbox.ProposeReview(ctx, *run.ReviewRequestID)
	return err
}

func (w *runEndedWorker) moveReviewed(ctx context.Context, run runs.Run) error {
	if run.ChangeSetID == nil {
		return nil
	}
	return moveReviewed(ctx, w.engineer, w.outbox, *run.ChangeSetID)
}
