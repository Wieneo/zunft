package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/changeset"
	"zunft/internal/outbox"
	"zunft/internal/runs"
	"zunft/internal/sandbox"
)

// RunArgs starts one agent run.
type RunArgs struct {
	RunID uuid.UUID `json:"runId"`
}

func (RunArgs) Kind() string { return "run" }

// A run that fails isn't retried by River: an engineer starts it again, or the work organizer
// retries a case's part. Runs have a queue of their own: they hold a worker slot for up to an
// hour, and mustn't hold up the heartbeat, syncs and checks.
func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1, Queue: QueueRuns}
}

// QueueRuns is the queue agent runs wait in.
const QueueRuns = "runs"

// RunQueue starts runs through River, in the transaction that creates them.
type RunQueue struct{ Client *river.Client[pgx.Tx] }

func (q RunQueue) EnqueueRun(ctx context.Context, tx pgx.Tx, runID uuid.UUID) error {
	_, err := q.Client.InsertTx(ctx, tx, RunArgs{RunID: runID}, nil)
	return err
}

func (q RunQueue) EnqueueChangeSetCheck(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := q.Client.InsertTx(ctx, tx, ChangeSetCheckArgs{ChangeSetID: id}, nil)
	return err
}

func (q RunQueue) EnqueueOutbox(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := q.Client.InsertTx(ctx, tx, OutboxArgs{ItemID: id}, nil)
	return err
}

type runWorker struct {
	river.WorkerDefaults[RunArgs]
	runs    *runs.Service
	outbox  *outbox.Service // proposes posting reviews of pull requests
	backend sandbox.Backend
	url     string // the server's internal address, as the run reaches it
	gitURL  string // the worker's internal address, as the run reaches it
	log     *slog.Logger
	// id names this worker process as the one watching a run (its lease); stopping closes when
	// the process stops, so it hands its runs over instead of abandoning them.
	id       string
	stopping <-chan struct{}
	// applyAudit records an Auditor run's findings once it ended, applyCatalog an Indexer run's
	// services (D81).
	applyAudit ApplyAudit
	// applyCompaction records a Compactor run's judgements once it ended (D90).
	applyCompaction func(ctx context.Context, run runs.Run) error
	applyDesign     func(ctx context.Context, run runs.Run) error
	applyCatalog    func(ctx context.Context, run runs.Run) error
}

// A watcher renews its lease every runRenew; it lapses after runLease without renewal, and then
// another worker takes the run over within runAdoptEvery.
const (
	runLease      = 90 * time.Second
	runRenew      = 30 * time.Second
	runAdoptEvery = 30 * time.Second
)

// Timeout: the run's own deadline ends it; this is only the outer bound.
func (w *runWorker) Timeout(*river.Job[RunArgs]) time.Duration { return 6 * time.Hour }

func (w *runWorker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	id := job.Args.RunID
	run, err := w.runs.Run(ctx, id)
	if err != nil || run.Status != "queued" {
		return err // cancelled before it started, or done already
	}
	if w.backend == nil {
		_, err := w.runs.Finish(ctx, id, "failed", "Agent runs are off in this deployment (ZUNFT_RUN_BACKEND=none).")
		return err
	}
	run, token, err := w.runs.Start(ctx, id)
	if err != nil {
		return err
	}
	ctx, stop := watchDeadline(ctx, run)
	defer stop(nil)
	limit := time.Duration(run.TimeLimitSeconds) * time.Second
	w.runs.Note(ctx, id, fmt.Sprintf("Started with %s on the %s backend. Time limit %d min of work, until %s; time its model calls wait for a slot is added, up to %s at the latest. Then the run is stopped.",
		run.Harness, w.backend.Name(), int(limit.Minutes()), run.Deadline.Local().Format("15:04"), run.LatestDeadline().Local().Format("15:04")))

	spec := sandbox.Spec{RunID: id, Token: token, URL: w.url, GitURL: w.gitURL}
	res, resumable := w.backend.(sandbox.Resumable)
	if !resumable {
		// Docker and process (development): the run lives and dies with this worker.
		go w.stopWhenCancelled(ctx, stop, id)
		out, runErr := w.backend.Run(ctx, spec)
		return w.conclude(ctx, id, out, runErr)
	}
	if _, err := w.runs.ClaimSupervision(ctx, id, w.id, runLease); err != nil {
		return err
	}
	if err := res.Start(ctx, spec, run.LatestDeadline()); err != nil {
		res.Stop(id)
		return w.conclude(ctx, id, "", err)
	}
	return w.supervise(ctx, stop, id, res)
}

// errPastDeadline stops a run whose deadline passed. The deadline moves while the run goes on
// (D84), so the worker checks it with the run's status instead of fixing it in the context.
var errPastDeadline = errors.New("the run passed its deadline")

// watchDeadline gives a started run's context its latest possible deadline as the outer bound;
// stop(errPastDeadline) ends it at its actual one.
func watchDeadline(ctx context.Context, run runs.Run) (context.Context, context.CancelCauseFunc) {
	ctx, stop := context.WithCancelCause(ctx)
	ctx, cancel := context.WithDeadline(ctx, run.LatestDeadline())
	return ctx, func(cause error) {
		stop(cause)
		cancel()
	}
}

// timedOut reports whether the run's context ended because the run ran out of time.
func timedOut(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(context.Cause(ctx), errPastDeadline)
}

// checkRun stops the run when it ended elsewhere (cancelled in the UI) or passed its deadline.
func checkRun(r runs.Run, stop context.CancelCauseFunc) bool {
	switch {
	case r.Status != "running":
		stop(nil)
		return true
	case time.Now().After(r.Deadline):
		stop(errPastDeadline)
		return true
	}
	return false
}

// stopWhenCancelled stops the run when someone cancels it in the UI, or when it passes its
// deadline.
func (w *runWorker) stopWhenCancelled(ctx context.Context, stop context.CancelCauseFunc, id uuid.UUID) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if r, err := w.runs.Run(ctx, id); err == nil && checkRun(r, stop) {
				return
			}
		}
	}
}

// supervise watches a started run on a resumable backend to its end, renewing this worker's
// lease. When this worker stops, it hands the run over: the run goes on, and another worker (or
// this one, restarted) watches it on. When another worker took the lease, it leaves the run to
// that one.
func (w *runWorker) supervise(ctx context.Context, stop context.CancelCauseFunc, id uuid.UUID, res sandbox.Resumable) error {
	lost := make(chan struct{})
	go func() {
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		renewed := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopping:
				stop(nil)
				return
			case <-tick.C:
				if r, err := w.runs.Run(ctx, id); err == nil && checkRun(r, stop) {
					return // cancelled in the UI, ended elsewhere, or past its deadline
				}
				if time.Since(renewed) < runRenew {
					continue
				}
				if ok, err := w.runs.ClaimSupervision(ctx, id, w.id, runLease); err == nil && !ok {
					close(lost)
					stop(nil)
					return
				} else if err == nil {
					renewed = time.Now()
				}
			}
		}
	}()

	out, runErr := res.Wait(ctx, id)
	select {
	case <-lost:
		w.log.Info("run: another worker watches it now", "run", id)
		return nil
	default:
	}
	if stopped(w.stopping) && !timedOut(ctx) {
		bg := context.WithoutCancel(ctx)
		if r, err := w.runs.Run(bg, id); err == nil && r.Status == "running" {
			if err := w.runs.ReleaseSupervision(bg, id, w.id); err != nil {
				return err
			}
			if c, err := river.ClientFromContextSafely[pgx.Tx](ctx); err == nil {
				if _, err := c.Insert(bg, RunWatchArgs{RunID: id}, nil); err != nil {
					w.log.Warn("run: hand over", "run", id, "err", err)
				}
			}
			w.log.Info("run: handed over, the worker stops", "run", id)
			return nil
		}
	}
	res.Stop(id)
	return w.conclude(ctx, id, out, runErr)
}

func stopped(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// conclude records how a run ended, once its runner is done or stopped, and moves on what
// waits for it: the next summary, the review case.
func (w *runWorker) conclude(ctx context.Context, id uuid.UUID, out string, runErr error) error {
	bg := context.WithoutCancel(ctx)
	run, err := w.runs.Run(bg, id)
	if err != nil {
		return err
	}
	switch {
	case run.Status != "running":
		// Cancelled, or expired elsewhere: that outcome stands.
	case timedOut(ctx):
		_, err = w.runs.Finish(bg, id, "timed_out", "The run took longer than its time limit, with the time it waited for the model added.")
	case run.SubmittedAt != nil && run.Role == "engineer":
		// The agent submitted; the runner then had to upload the change.
		missing, merr := w.runs.MarkChangeSetMissing(bg, id)
		if merr != nil {
			return merr
		}
		if missing {
			reason := "The agent submitted its result, but the runner didn't upload the change."
			if runErr != nil {
				reason = fmt.Sprintf("%s %v. %s", reason, runErr, out)
			}
			_, err = w.runs.Finish(bg, id, "failed", reason)
		} else {
			_, err = w.runs.Finish(bg, id, "succeeded", "")
		}
	case run.SubmittedAt != nil:
		_, err = w.runs.Finish(bg, id, "succeeded", "")
	default:
		reason := "The agent ended without submitting its result."
		if runErr != nil {
			reason = fmt.Sprintf("%v. %s", runErr, out)
		}
		_, err = w.runs.Finish(bg, id, "failed", reason)
	}
	if err != nil {
		return err
	}
	// An Indexer run ended: its summary failed if it has none, and the next summary starts now
	// rather than at the next sweep.
	if run.Role == "indexer" {
		if r, err := w.runs.Run(bg, id); err == nil {
			if err := w.runs.FinishSummary(bg, r); err != nil {
				w.log.Warn("summary: finish", "run", id, "err", err)
			}
			if w.applyCatalog != nil {
				if err := w.applyCatalog(bg, r); err != nil {
					w.log.Warn("catalog: from the summary", "run", id, "err", err)
				}
			}
		}
		if c, err := river.ClientFromContextSafely[pgx.Tx](ctx); err == nil {
			if _, err := c.Insert(bg, SummarySweepArgs{}, nil); err != nil {
				w.log.Warn("summary: start the next", "err", err)
			}
		}
	}
	// An Engineer run ended: if its change waits for decisions on dependencies that are all in
	// by now, a new run continues it (D99); and the next automatic fix may start now (D95).
	if run.Role == "engineer" {
		if err := w.runs.ContinueAfterDependencies(bg, id); err != nil {
			w.log.Warn("run: continue after dependencies", "run", id, "err", err)
		}
		if c, err := river.ClientFromContextSafely[pgx.Tx](ctx); err == nil {
			if _, err := c.Insert(bg, FixSweepArgs{}, nil); err != nil {
				w.log.Warn("fixer: start the next", "err", err)
			}
		}
	}
	// An Auditor run ended: Zunft checks what it reported and stores the findings that hold;
	// the next audit starts now.
	// An Auditor run that checked one finding again (D104): it either said, or the check failed.
	if run.Role == "auditor" && run.FindingCheckID != nil {
		if r, err := w.runs.Run(bg, id); err == nil {
			if err := w.runs.FindingCheckRunEnded(bg, r); err != nil {
				w.log.Warn("finding check: end", "run", id, "err", err)
			}
		}
	} else if run.Role == "auditor" {
		if r, err := w.runs.Run(bg, id); err == nil && w.applyAudit != nil {
			if err := w.applyAudit(bg, r); err != nil {
				w.log.Warn("audit: record", "run", id, "err", err)
			}
		}
		if c, err := river.ClientFromContextSafely[pgx.Tx](ctx); err == nil {
			if _, err := c.Insert(bg, AuditSweepArgs{}, nil); err != nil {
				w.log.Warn("audit: start the next", "err", err)
			}
		}
	}
	// A Compactor run ended: Zunft checks the evidence of its judgements and stores them; the
	// next check starts now.
	if run.Role == "compactor" {
		if r, err := w.runs.Run(bg, id); err == nil && w.applyCompaction != nil {
			if err := w.applyCompaction(bg, r); err != nil {
				w.log.Warn("compactor: record", "run", id, "err", err)
			}
		}
		if c, err := river.ClientFromContextSafely[pgx.Tx](ctx); err == nil {
			if _, err := c.Insert(bg, CompactorSweepArgs{}, nil); err != nil {
				w.log.Warn("compactor: start the next", "err", err)
			}
		}
	}
	// An Architect run ended: Zunft checks its design's evidence, and the design waits for an
	// engineer (D103).
	if run.Role == "architect" && w.applyDesign != nil {
		if r, err := w.runs.Run(bg, id); err == nil {
			if err := w.applyDesign(bg, r); err != nil {
				w.log.Warn("architect: record the design", "run", id, "err", err)
			}
		}
	}
	// A case's part or synthesis ended: move the case on.
	if run.PartID != nil {
		if r, err := w.runs.Run(bg, id); err == nil && r.PartID != nil {
			if c, err := w.runs.SplitOfPart(bg, *r.PartID); err == nil {
				if err := w.runs.AdvanceSplit(bg, c); err != nil {
					w.log.Warn("case: advance", "case", c, "err", err)
				}
			}
		}
	}
	// QA reviewed a change of Zunft's own before the ack: its push waits for the ack now, or the
	// Engineer revises it (D102).
	if run.Role == "qa" && run.ChangeSetID != nil {
		moveReviewed(bg, w.runs, w.outbox, w.log, *run.ChangeSetID)
	}
	// A review of a pull request on GitHub is done: posting it waits in its case (step 5b).
	if run.Role == "qa" && run.ReviewRequestID != nil && w.outbox != nil {
		if _, err := w.outbox.ProposeReview(bg, *run.ReviewRequestID); err != nil {
			w.log.Warn("outbox: propose the review", "reviewRequest", *run.ReviewRequestID, "err", err)
		}
	}
	return nil
}

// RunWatchArgs watches a running run on whose worker stopped or died (worker HA).
type RunWatchArgs struct {
	RunID uuid.UUID `json:"runId"`
}

func (RunWatchArgs) Kind() string { return "run_watch" }

// In the runs' queue: watching holds a slot for the rest of the run, like starting it did.
func (RunWatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1, Queue: QueueRuns, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type runWatchWorker struct {
	river.WorkerDefaults[RunWatchArgs]
	*runWorker
}

func (w *runWatchWorker) Timeout(*river.Job[RunWatchArgs]) time.Duration { return 6 * time.Hour }

func (w *runWatchWorker) Work(ctx context.Context, job *river.Job[RunWatchArgs]) error {
	id := job.Args.RunID
	res, ok := w.backend.(sandbox.Resumable)
	if !ok {
		return nil
	}
	run, err := w.runs.Run(ctx, id)
	if err != nil || run.Status != "running" {
		return err
	}
	if claimed, err := w.runs.ClaimSupervision(ctx, id, w.id, runLease); err != nil || !claimed {
		return err // another worker watches it
	}
	ctx, stop := watchDeadline(ctx, run)
	defer stop(nil)
	w.runs.Note(ctx, id, "The worker watching this run stopped; worker "+w.id+" watches it on. The run itself went on.")
	return w.supervise(ctx, stop, id, res)
}

// RunAdoptArgs finds running runs whose watcher's lease lapsed, e.g. because its worker died,
// and lets a worker watch each one on.
type RunAdoptArgs struct{}

func (RunAdoptArgs) Kind() string { return "run_adopt" }

type runAdoptWorker struct {
	river.WorkerDefaults[RunAdoptArgs]
	runs *runs.Service
	log  *slog.Logger
}

func (w *runAdoptWorker) Work(ctx context.Context, _ *river.Job[RunAdoptArgs]) error {
	ids, err := w.runs.RunsToAdopt(ctx, 100)
	if err != nil {
		return err
	}
	c, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := c.Insert(ctx, RunWatchArgs{RunID: id}, nil); err != nil {
			return err
		}
		w.log.Info("run: its watcher is gone; another worker takes it over", "run", id)
	}
	return nil
}

// RunExpireArgs ends runs that outlived their deadline, e.g. because a worker died.
type RunExpireArgs struct{}

func (RunExpireArgs) Kind() string { return "run_expire" }

type runExpireWorker struct {
	river.WorkerDefaults[RunExpireArgs]
	runs *runs.Service
	log  *slog.Logger
	// fetchTimeout: also sweep dependency requests (D99), failing fetches older than this.
	fetchTimeout time.Duration
}

func (w *runExpireWorker) Work(ctx context.Context, _ *river.Job[RunExpireArgs]) error {
	n, err := w.runs.ExpireOverdue(ctx)
	if n > 0 {
		w.log.Info("runs past their deadline ended", "count", n)
	}
	if err != nil {
		return err
	}
	if w.fetchTimeout > 0 {
		return w.runs.SweepDependencies(ctx, w.fetchTimeout)
	}
	return nil
}

// ChangeSetCheckArgs checks an uploaded change set.
type ChangeSetCheckArgs struct {
	ChangeSetID uuid.UUID `json:"changeSetId"`
}

func (ChangeSetCheckArgs) Kind() string { return "change_set_check" }

func (ChangeSetCheckArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

type changeSetCheckWorker struct {
	river.WorkerDefaults[ChangeSetCheckArgs]
	runs    *runs.Service
	outbox  *outbox.Service
	checker *changeset.Checker
	log     *slog.Logger
}

func (w *changeSetCheckWorker) Timeout(*river.Job[ChangeSetCheckArgs]) time.Duration {
	return 10 * time.Minute
}

func (w *changeSetCheckWorker) Work(ctx context.Context, job *river.Job[ChangeSetCheckArgs]) error {
	id := job.Args.ChangeSetID
	tc, err := w.runs.ChangeSetToCheck(ctx, id)
	if err != nil {
		return err
	}
	if tc.ChangeSet.Status != "checking" {
		// Checked already, e.g. when proposing the push failed: propose it now.
		if tc.ChangeSet.Status == "ready" {
			if _, err := w.outbox.ProposeChangeSet(ctx, tc.ChangeSet); err != nil && !errors.Is(err, outbox.ErrNotLatest) {
				return err
			}
		}
		return nil
	}
	var res changeset.Result
	if len(tc.Bundle) > 0 {
		res, err = w.checker.Check(ctx, tc.Repo, tc.ChangeSet, tc.Bundle)
		if err != nil {
			if job.Attempt < job.MaxAttempts {
				return err // try again
			}
			w.log.Error("change set check", "changeSet", id, "err", err)
			res.Checks = append(res.Checks, runs.Check{Name: "Checks ran", OK: false, Detail: "The checks couldn't run: " + err.Error()})
		}
	}
	// The parts in other repositories (D92): each checked against its own repository; the
	// change set passes only when they all do.
	for _, p := range tc.Repos {
		part := tc.ChangeSet
		part.Branch, part.BaseSHA, part.HeadSHA = p.Part.Branch, p.Part.BaseSHA, p.Part.HeadSHA
		pr, err := w.checker.Check(ctx, p.Repo, part, p.Bundle)
		if err != nil {
			if job.Attempt < job.MaxAttempts {
				return err
			}
			w.log.Error("change set check", "changeSet", id, "repo", p.Repo.Name, "err", err)
			pr.Checks = append(pr.Checks, runs.Check{Name: "Checks ran", OK: false, Detail: "The checks couldn't run: " + err.Error()})
		}
		if err := w.runs.RecordRepoCheck(ctx, id, p.Repo.ID, pr.Checks, pr.Files, pr.Diff); err != nil {
			return err
		}
		for _, c := range pr.Checks {
			c.Name = p.Repo.Name + ": " + c.Name
			res.Checks = append(res.Checks, c)
		}
	}
	cs, err := w.runs.FinishCheck(ctx, id, res.Checks, res.Files, res.Diff)
	if err != nil || cs.Status != "ready" {
		return err
	}
	// A checked change set waits in the outbox for an engineer's ack before it's pushed.
	if _, err := w.outbox.ProposeChangeSet(ctx, cs); err != nil && !errors.Is(err, outbox.ErrNotLatest) {
		return err
	}
	return nil
}

// OutboxArgs carries out an acked outbox item.
type OutboxArgs struct {
	ItemID uuid.UUID `json:"itemId"`
}

func (OutboxArgs) Kind() string { return "outbox" }

func (OutboxArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

type outboxWorker struct {
	river.WorkerDefaults[OutboxArgs]
	outbox *outbox.Service
}

func (w *outboxWorker) Timeout(*river.Job[OutboxArgs]) time.Duration { return 10 * time.Minute }

func (w *outboxWorker) Work(ctx context.Context, job *river.Job[OutboxArgs]) error {
	return w.outbox.Execute(ctx, job.Args.ItemID, job.Attempt >= job.MaxAttempts)
}
