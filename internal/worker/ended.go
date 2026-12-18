package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"zunft/internal/audit"
	"zunft/internal/engineer"
	"zunft/internal/enum"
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
	// complete asks the model for one short paragraph on what a run that failed or timed out was
	// stuck on (D142); ReasoningEffort passes to the model if set. Nil: the handover stays facts.
	// They travel like the worker's other model calls (llm.HTTPComplete).
	complete        func(ctx context.Context, request []byte) ([]byte, error)
	reasoningEffort string
}

func (w *runEndedWorker) Work(ctx context.Context, job *river.Job[RunEndedArgs]) error {
	run, err := w.runs.Run(ctx, job.Args.RunID)
	if err != nil {
		return err
	}
	var errs []error
	// The handover of a run that ended without its work being ready (D142), before what follows
	// the run: a continuation or retry reads it. Idempotent: a run keeps the handover it has.
	if err := w.recordHandover(ctx, run); err != nil {
		errs = append(errs, err)
	}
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

// recordHandover writes what a run that ended without its work being ready was doing and got
// stuck on (D142), from the run's own record, and asks the model for a short closing paragraph
// when the run failed or hit its time limit. The run that continues or retries the work is told
// it; the run's page shows it. A run that handed in its work already has its result, so it stays
// out. Idempotent: a run keeps the handover it has.
func (w *runEndedWorker) recordHandover(ctx context.Context, run runs.Run) error {
	switch run.Status {
	case enum.RunFailed, enum.RunTimedOut, enum.RunCancelled:
	default:
		return nil
	}
	existing, err := w.runs.Handover(ctx, run.ID)
	if err != nil {
		return err
	}
	if existing != "" {
		return nil
	}
	digest, err := w.runs.HandoverDigest(ctx, run)
	if err != nil {
		return err
	}
	// A person cancelled the run: they know why it stopped; the facts are enough.
	if w.complete != nil && run.Status != enum.RunCancelled {
		if s, err := w.digestSummary(ctx, digest); err == nil && s != "" {
			digest += "\n\nWhat it got stuck on: " + s
		} else if err != nil {
			w.log.Warn("run handover: the model's paragraph", "run", run.ID, "err", err)
		}
	}
	return w.runs.SetHandover(ctx, run.ID, digest)
}

const digestInstructions = `You are Zunft, keeping the memory of its agent runs. A run of one of its agents failed or hit its time limit. From the facts below, write one short paragraph an engineer would read: what the run was trying to do, where it got stuck, and what it had concluded so far. If the facts don't say, say only that. At most 120 words. Answer as JSON: {"summary": "..."}.`

// digestSummary asks the model for the closing paragraph of a run's handover. A failure or a
// paragraph that doesn't come back as text is not a failure of the run's end: the handover keeps
// its facts.
func (w *runEndedWorker) digestSummary(ctx context.Context, facts string) (string, error) {
	req := map[string]any{
		"messages": []map[string]string{
			{"role": "system", "content": digestInstructions},
			{"role": "user", "content": "<<<FACTS\n" + facts + "\nFACTS>>>"},
		},
		"response_format": map[string]string{"type": "json_object"},
		"temperature":     0,
		"max_tokens":      300,
	}
	if w.reasoningEffort != "" {
		req["reasoning_effort"] = w.reasoningEffort
	}
	body, _ := json.Marshal(req)
	res, err := w.complete(ctx, body)
	if err != nil {
		return "", err
	}
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(res, &answer); err != nil || len(answer.Choices) == 0 {
		return "", errors.New("the model's answer wasn't readable")
	}
	content := answer.Choices[0].Message.Content
	start, end := strings.Index(content, "{"), strings.LastIndex(content, "}")
	if start < 0 || end < start {
		return "", errors.New("the model didn't answer with JSON")
	}
	var v struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &v); err != nil {
		return "", err
	}
	return strings.TrimSpace(v.Summary), nil
}
