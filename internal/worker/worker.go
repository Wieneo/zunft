// Package worker runs Zunft's background jobs on River, a job queue in Postgres: the
// heartbeat that shows the worker is alive, memory expiry, and pruning old model-call records.
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"zunft/internal/agents"
	"zunft/internal/audit"
	"zunft/internal/cases"
	"zunft/internal/changeset"
	"zunft/internal/chat"
	"zunft/internal/compactor"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/fixer"
	"zunft/internal/gitauth"
	"zunft/internal/indexer"
	"zunft/internal/jira"
	"zunft/internal/llm"
	"zunft/internal/memory"
	"zunft/internal/outbox"
	"zunft/internal/pulls"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/sandbox"
	"zunft/internal/sources"
)

// Deps are the services the jobs use.
type Deps struct {
	Core   *core.Core
	Memory *memory.Service
	LLM    *llm.Store // nil: no model-call records to prune
	// Chat: the chat's rounds and case suggestions to prune (D116); nil: none.
	Chat *chat.Store
	// The runs core and each agent's service; without Runs, this worker doesn't run agents.
	agents.Set
	Backend sandbox.Backend
	// Outbox proposes checked change sets and carries out acked items.
	Outbox *outbox.Service
	// GitAuth is each repository's credential for its remote.
	GitAuth gitauth.Lookup
	// Sources lists git servers' repositories (D77); nil: no sources.
	Sources *sources.Service
	// Jira polls the connected Jira projects (step 9d); nil: no Jira. JiraLearner reads their
	// finished issues for knowledge worth keeping; nil: it doesn't.
	Jira        *jira.Service
	JiraLearner *jira.Learner
	// Cache is the repo cache, fetched every RepoSyncInterval; AfterSync runs after each fetch.
	Cache            *repocache.Cache
	RepoSyncInterval time.Duration
	AfterSync        AfterSync
	// Fetch configures dependency requests (D99); nil: runs can't get dependencies.
	Fetch *FetchDeps
	// Cases are marked done when everything in them shipped (D101); nil: never.
	Cases *cases.Service
	// RunWorkers is how many agent runs this worker runs at once.
	RunWorkers int
	// Retry is when failed reviews and Engineer runs are started again (D86).
	Retry runs.Retry
	// Complete asks the model over Zunft's model proxy (llm.HTTPComplete), for the short
	// paragraph of a failed run's handover (D142); ReasoningEffort passes to the model if set.
	// Nil: handovers stay facts.
	Complete        func(ctx context.Context, request []byte) ([]byte, error)
	ReasoningEffort string
	// Summaries bounds the Indexer runs that summarise repositories (D77).
	Summaries indexer.SummaryLimits
	// Audits bounds the Auditor runs (D81); ApplyAudit records an audit when its run ends.
	Audits     audit.AuditLimits
	ApplyAudit ApplyAudit
	// ApplyCatalog takes an Indexer run's services into the catalog when its summary is done (D81).
	ApplyCatalog func(ctx context.Context, run runs.Run) error
	// ApplyDesign checks an Architect run's design when the run ended (D103).
	ApplyDesign func(ctx context.Context, run runs.Run) error
	// Planner starts the Compactor's checks of open findings against related repositories (D90);
	// ApplyCompaction records one when its run ends. Nil: no Compactor.
	Planner         *compactor.Planner
	ApplyCompaction func(ctx context.Context, run runs.Run) error
	// Fixer starts automatic fixes of open findings when the model has room (D95). Nil: none.
	Fixer *fixer.Service
	// Pulls handles GitHub's webhooks (step 5b); nil without them.
	Pulls *pulls.Service
	// How runs reach the server's and the worker's internal ports.
	RunURL    string
	RunGitURL string
	Version   string
	Log       *slog.Logger

	// stopping closes when the worker stops (Run sets it): it hands its runs over.
	stopping <-chan struct{}
}

// processID names this worker process: in its heartbeat, and as the watcher of its runs. In a
// StatefulSet the host name is the pod's name (zunft-worker-0).
var processID = func() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}()

var started = time.Now()

type HeartbeatArgs struct{}

func (HeartbeatArgs) Kind() string { return "heartbeat" }

type heartbeatWorker struct {
	river.WorkerDefaults[HeartbeatArgs]
	core      *core.Core
	id        string
	version   string
	startedAt time.Time
}

func (w *heartbeatWorker) Work(ctx context.Context, _ *river.Job[HeartbeatArgs]) error {
	return w.core.Heartbeat(ctx, w.id, w.version, w.startedAt)
}

type MemoryExpireArgs struct{}

func (MemoryExpireArgs) Kind() string { return "memory_expire" }

type memoryExpireWorker struct {
	river.WorkerDefaults[MemoryExpireArgs]
	memory *memory.Service
	log    *slog.Logger
}

func (w *memoryExpireWorker) Work(ctx context.Context, _ *river.Job[MemoryExpireArgs]) error {
	n, err := w.memory.ExpireDue(ctx)
	if n > 0 {
		w.log.Info("memory entries expired", "count", n)
	}
	return err
}

type LLMPruneArgs struct{}

func (LLMPruneArgs) Kind() string { return "llm_prune" }

type llmPruneWorker struct {
	river.WorkerDefaults[LLMPruneArgs]
	store *llm.Store
	log   *slog.Logger
}

func (w *llmPruneWorker) Work(ctx context.Context, _ *river.Job[LLMPruneArgs]) error {
	n, err := w.store.Prune(ctx, time.Now().Add(-llm.Retention))
	if n > 0 {
		w.log.Info("old model-call records deleted", "count", n)
	}
	return err
}

// ChatPruneArgs deletes what the chat kept longer than its retention (D116, D117): the rounds
// behind harnesses' answers, case suggestions nobody opened, and threads nobody asked in.
type ChatPruneArgs struct{}

func (ChatPruneArgs) Kind() string { return "chat_prune" }

type chatPruneWorker struct {
	river.WorkerDefaults[ChatPruneArgs]
	store *chat.Store
	log   *slog.Logger
}

func (w *chatPruneWorker) Work(ctx context.Context, _ *river.Job[ChatPruneArgs]) error {
	n, err := w.store.Prune(ctx, time.Now())
	if n > 0 {
		w.log.Info("old chat rounds, case suggestions and threads deleted", "count", n)
	}
	return err
}

// TranscriptPruneArgs deletes run transcripts older than their retention (D25).
type TranscriptPruneArgs struct{}

func (TranscriptPruneArgs) Kind() string { return "transcript_prune" }

type transcriptPruneWorker struct {
	river.WorkerDefaults[TranscriptPruneArgs]
	runs *runs.Service
	log  *slog.Logger
}

func (w *transcriptPruneWorker) Work(ctx context.Context, _ *river.Job[TranscriptPruneArgs]) error {
	n, err := w.runs.PruneTranscripts(ctx, time.Now().Add(-runs.TranscriptRetention))
	if n > 0 {
		w.log.Info("old transcript events deleted", "count", n)
	}
	return err
}

// New builds the River client with all workers and periodic jobs.
func New(pool *pgxpool.Pool, d Deps) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &heartbeatWorker{core: d.Core, id: processID, version: d.Version, startedAt: started})
	river.AddWorker(workers, &memoryExpireWorker{memory: d.Memory, log: d.Log})
	periodic := []*river.PeriodicJob{
		river.NewPeriodicJob(
			river.PeriodicInterval(core.HeartbeatEvery),
			func() (river.JobArgs, *river.InsertOpts) { return HeartbeatArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		),
		river.NewPeriodicJob(
			river.PeriodicInterval(6*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return MemoryExpireArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		),
	}
	if d.Runs != nil {
		river.AddWorker(workers, &changeSetCheckWorker{engineer: d.Engineer, outbox: d.Outbox, checker: &changeset.Checker{Auth: d.GitAuth, Cache: d.Cache}, log: d.Log})
		river.AddWorker(workers, &outboxWorker{outbox: d.Outbox})
		rw := &runWorker{runs: d.Runs, engineer: d.Engineer, backend: d.Backend, url: d.RunURL, gitURL: d.RunGitURL, log: d.Log, id: processID, stopping: d.stopping}
		river.AddWorker(workers, rw)
		river.AddWorker(workers, &runEndedWorker{
			runs: d.Runs, qa: d.QA, engineer: d.Engineer, indexer: d.Indexer, audit: d.Audit, outbox: d.Outbox, log: d.Log,
			applyAudit: d.ApplyAudit, applyCatalog: d.ApplyCatalog, applyCompaction: d.ApplyCompaction, applyDesign: d.ApplyDesign,
			complete: d.Complete, reasoningEffort: d.ReasoningEffort,
		})
		river.AddWorker(workers, &runWatchWorker{runWorker: rw})
		river.AddWorker(workers, &runAdoptWorker{runs: d.Runs, log: d.Log})
		expire := &runExpireWorker{runs: d.Runs, deps: d.Dependencies, log: d.Log}
		if d.Fetch != nil && d.Cache != nil {
			river.AddWorker(workers, &dependencyCheckWorker{runs: d.Runs, deps: d.Dependencies, cache: d.Cache, image: d.Fetch.Image, log: d.Log})
			river.AddWorker(workers, &dependencyFetchWorker{runs: d.Runs, deps: d.Dependencies, backend: d.Backend, cfg: *d.Fetch, log: d.Log})
			expire.fetchTimeout = d.Fetch.Timeout
		}
		river.AddWorker(workers, expire)
		river.AddWorker(workers, &reviewStartWorker{qa: d.QA, cache: d.Cache, log: d.Log})
		river.AddWorker(workers, &splitSweepWorker{qa: d.QA, log: d.Log})
		river.AddWorker(workers, &summarySweepWorker{indexer: d.Indexer, limits: d.Summaries, log: d.Log})
		river.AddWorker(workers, &auditSweepWorker{audit: d.Audit, limits: d.Audits, log: d.Log})
		river.AddWorker(workers, &retrySweepWorker{qa: d.QA, engineer: d.Engineer, retry: d.Retry, log: d.Log})
		river.AddWorker(workers, &dependentsSweepWorker{engineer: d.Engineer, log: d.Log})
		river.AddWorker(workers, &compactorSweepWorker{compactor: d.Planner, log: d.Log})
		river.AddWorker(workers, &fixSweepWorker{fixer: d.Fixer, log: d.Log})
		river.AddWorker(workers, &qaSweepWorker{engineer: d.Engineer, outbox: d.Outbox, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(2*time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return DependentsSweepArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
		river.AddWorker(workers, &transcriptPruneWorker{runs: d.Runs, log: d.Log})
		periodic = append(periodic,
			river.NewPeriodicJob(
				river.PeriodicInterval(runAdoptEvery),
				func() (river.JobArgs, *river.InsertOpts) { return RunAdoptArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return RunExpireArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return SplitSweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(5*time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return SummarySweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(5*time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return AuditSweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(5*time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return RetrySweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(5*time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return CompactorSweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			// Often: whether the model has room changes by the minute.
			river.NewPeriodicJob(
				river.PeriodicInterval(2*time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return FixSweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return QASweepArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(24*time.Hour),
				func() (river.JobArgs, *river.InsertOpts) { return TranscriptPruneArgs{}, nil },
				&river.PeriodicJobOpts{RunOnStart: true},
			),
		)
	}
	if d.Cases != nil {
		river.AddWorker(workers, &caseSettleWorker{cases: d.Cases})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return CaseSettleArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.Pulls != nil {
		river.AddWorker(workers, &gitHubEventWorker{pulls: d.Pulls})
		river.AddWorker(workers, &pullChecksWorker{pulls: d.Pulls})
		river.AddWorker(workers, &pullChecksSweepWorker{pulls: d.Pulls})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return PullChecksSweepArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
		river.AddWorker(workers, &pullConflictsSweepWorker{pulls: d.Pulls})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return PullConflictsSweepArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
		river.AddWorker(workers, &gitHubPruneWorker{pulls: d.Pulls, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return GitHubPruneArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.Sources != nil {
		river.AddWorker(workers, &sourceSyncWorker{sources: d.Sources, log: d.Log})
		river.AddWorker(workers, &appSyncWorker{sources: d.Sources, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(15*time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return SourceSyncArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.Jira != nil {
		// Every 5 minutes (D35): Jira may not send webhooks.
		river.AddWorker(workers, &jiraSyncWorker{jira: d.Jira, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(5*time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return JiraSyncArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.JiraLearner != nil {
		river.AddWorker(workers, &jiraLearnWorker{learner: d.JiraLearner, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(5*time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return JiraLearnArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.Runs != nil && d.Cache != nil {
		river.AddWorker(workers, &repoSyncWorker{runs: d.Runs, cache: d.Cache, after: d.AfterSync, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(d.RepoSyncInterval),
			func() (river.JobArgs, *river.InsertOpts) { return RepoSyncArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.LLM != nil {
		river.AddWorker(workers, &llmPruneWorker{store: d.LLM, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return LLMPruneArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	if d.Chat != nil {
		river.AddWorker(workers, &chatPruneWorker{store: d.Chat, log: d.Log})
		periodic = append(periodic, river.NewPeriodicJob(
			river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return ChatPruneArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true},
		))
	}
	return river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger: d.Log,
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: 4},
			QueueRuns:          {MaxWorkers: max(d.RunWorkers, 1)},
			QueueFetch:         {MaxWorkers: fetchParallel(d.Fetch)},
		},
		Workers:      workers,
		PeriodicJobs: periodic,
	})
}

// Run starts the worker and stops it gracefully when ctx is cancelled.
func Run(ctx context.Context, pool *pgxpool.Pool, d Deps) error {
	log := d.Log
	d.stopping = ctx.Done()
	client, err := New(pool, d)
	if err != nil {
		return err
	}
	// Each worker process reports itself, so the overview counts the workers alive; the
	// heartbeat job reaches only one of them.
	go func() {
		tick := time.NewTicker(core.HeartbeatEvery)
		defer tick.Stop()
		for {
			if err := d.Core.Heartbeat(ctx, processID, d.Version, started); err != nil && ctx.Err() == nil {
				log.Warn("heartbeat", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	// River's own context stays alive while the worker hands its runs over: the jobs watching runs
	// see stopping, hand over, and end; then River stops.
	if err := client.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	log.Info("worker started", "id", processID)
	<-ctx.Done()
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = client.Stop(stopCtx)
	if ferr := d.Core.Forget(stopCtx, processID); ferr != nil {
		log.Warn("heartbeat: forget", "err", ferr)
	}
	return err
}

func fetchParallel(f *FetchDeps) int {
	if f == nil {
		return 1
	}
	return max(f.Parallel, 1)
}

// CaseSettleArgs marks cases done once everything in them shipped or was decided, and opens done
// ones again when something new goes on in them (D101).
type CaseSettleArgs struct{}

func (CaseSettleArgs) Kind() string { return "case_settle" }

type caseSettleWorker struct {
	river.WorkerDefaults[CaseSettleArgs]
	cases *cases.Service
}

func (w *caseSettleWorker) Work(ctx context.Context, _ *river.Job[CaseSettleArgs]) error {
	return w.cases.Settle(ctx)
}

// QASweepArgs moves on the change sets QA reviewed before the ack whose runs ended without that
// following (D102): the backstop for the run-ended job. The same look, once a minute, proposes
// the pushes that waited for their case, and takes back those that wait for an ack while someone
// else pushed to their branch (D139).
type QASweepArgs struct{}

func (QASweepArgs) Kind() string { return "qa_sweep" }

type qaSweepWorker struct {
	river.WorkerDefaults[QASweepArgs]
	engineer *engineer.Service
	outbox   *outbox.Service
	log      *slog.Logger
}

func (w *qaSweepWorker) Work(ctx context.Context, _ *river.Job[QASweepArgs]) error {
	// Checked changes QA hasn't started on wait for their case's other tasks (D113): start those
	// whose case is through Implement, where the task that finished last didn't.
	if _, err := w.engineer.StartWaitingReviews(ctx); err != nil {
		w.log.Warn("qa: start the reviews that waited", "err", err)
	}
	ids, err := w.engineer.ReviewedChangeSets(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := moveReviewed(ctx, w.engineer, w.outbox, id); err != nil {
			w.log.Warn("qa: move the reviewed change set on", "changeSet", id, "err", err)
		}
	}
	// The pushes that waited propose once their case is through: e.g. the last task needed no
	// change, so there was nothing for a check worker to run.
	if err := w.outbox.ProposeWaitingChanges(ctx); err != nil {
		w.log.Warn("qa: propose the case's pushes", "err", err)
	}
	// A push that waits for its ack while someone else pushes to its branch is taken back, and
	// the change put on top of their commits where Zunft does that on its own (D139).
	if _, err := w.outbox.TakeBackMoved(ctx); err != nil {
		w.log.Warn("qa: the waiting pushes whose branch moved", "err", err)
	}
	return nil
}

// moveReviewed moves a change set on once QA's runs on it ended: its push waits for the ack now,
// with its case's other ready changes, or the Engineer revises it (D102).
func moveReviewed(ctx context.Context, r *engineer.Service, ob *outbox.Service, id uuid.UUID) error {
	cs, err := r.MoveReviewedChangeSet(ctx, id)
	if err != nil || cs == nil || ob == nil {
		return err
	}
	if err := ob.ProposeCaseChanges(ctx, cs.WorkItemID); err != nil {
		return fmt.Errorf("propose the reviewed change set: %w", err)
	}
	return nil
}
