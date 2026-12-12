package worker

import (
	"context"
	"log/slog"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/audit"
	"zunft/internal/runs"
)

// AuditSweepArgs starts Auditor runs for repositories due for an audit (D81), and ends audits
// whose run ended without the worker recording them.
type AuditSweepArgs struct{}

func (AuditSweepArgs) Kind() string { return "audit_sweep" }

// One sweep at a time: when an Auditor run ends, the next audit starts at once.
func (AuditSweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type auditSweepWorker struct {
	river.WorkerDefaults[AuditSweepArgs]
	audit  *audit.Service
	limits audit.AuditLimits
	log    *slog.Logger
}

func (w *auditSweepWorker) Work(ctx context.Context, _ *river.Job[AuditSweepArgs]) error {
	if n, err := w.audit.FailOrphanedAudits(ctx); err != nil {
		return err
	} else if n > 0 {
		w.log.Info("audits: ended without being recorded", "count", n)
	}
	n, err := w.audit.StartAudits(ctx, w.limits)
	if n > 0 {
		w.log.Info("audits: started", "count", n)
	}
	return err
}

// ApplyAudit checks what an Auditor run reported against the repository at the audited commit
// and stores the findings that hold (cmd/zunft builds it with the repo cache).
type ApplyAudit func(ctx context.Context, run runs.Run) error
