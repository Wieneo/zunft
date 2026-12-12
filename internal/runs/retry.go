package runs

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Retry is when Zunft starts a failed run again on its own (D86): After that long after the run
// ended, at most Times in a row. After that, a new commit or a person starts it again. A run a
// person cancelled isn't retried.
type Retry struct {
	After time.Duration
	Times int
}

var retryActor = core.Actor{Kind: "system", ID: "retry", Name: "Zunft"}

// RetryFailed starts the reviews and Engineer tickets again whose newest run failed, as r allows.
// Audits and summaries are retried by their sweeps. Parts of a large review are retried within
// their case. It returns how many it started.
func (s *Service) RetryFailed(ctx context.Context, r Retry) (int, error) {
	if s.runsOff() || r.Times <= 0 {
		return 0, nil
	}
	started := 0
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		var reviews []dbq.ReviewsToRetryRow
		var err error
		if !s.roleOff(RoleQA) {
			if reviews, err = q.ReviewsToRetry(ctx, dbq.ReviewsToRetryParams{RetryAfter: interval(r.After), Retries: int32(r.Times)}); err != nil {
				return err
			}
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		for _, rv := range reviews {
			if err := core.WriteAudit(ctx, q, retryActor, "review_request.retry", rv.ReviewRequestID.String(),
				map[string]any{"retry": rv.Failures, "of": r.Times}); err != nil {
				return err
			}
			if err := s.queue.EnqueueReviewStart(ctx, tx, rv.ReviewRequestID, rv.UserID, now); err != nil {
				return err
			}
			started++
		}
		var items []dbq.WorkItemsToRetryRow
		if !s.roleOff(RoleEngineer) {
			if items, err = q.WorkItemsToRetry(ctx, dbq.WorkItemsToRetryParams{RetryAfter: interval(r.After), Retries: int32(r.Times)}); err != nil {
				return err
			}
		}
		for _, it := range items {
			wi, err := q.GetWorkItem(ctx, it.WorkItemID)
			if err != nil {
				return err
			}
			by := it.RunBy // who started the failed run, else who made the ticket; nobody for Zunft's own (D95)
			if by == nil {
				by = it.TicketBy
			}
			run, err := s.startEngineer(ctx, tx, q, by, retryActor, wi)
			if err != nil {
				return err
			}
			if err := core.WriteAudit(ctx, q, retryActor, "run.retry", run.ID.String(),
				map[string]any{"workItem": wi.ID.String(), "retry": it.Failures, "of": r.Times}); err != nil {
				return err
			}
			started++
		}
		return nil
	})
	return started, err
}

// RetryResult is what starting an ended run's work again did: the new run, when it started at
// once, else what happens next.
type RetryResult struct {
	RunID *uuid.UUID `json:"runId,omitempty" doc:"The new run, when it started at once"`
	Note  string     `json:"note" doc:"What happens next, when no run started yet"`
}

// RetryRun starts an ended run's work again for a person, as the run's page offers, where its
// kind of work can be: the repository's summary or audit, the review of the change, or the
// ticket's Engineer run.
func (s *Service) RetryRun(ctx context.Context, by core.User, id uuid.UUID) (RetryResult, error) {
	r, err := s.Run(ctx, id)
	if err != nil {
		return RetryResult{}, err
	}
	if r.Status == "queued" || r.Status == "running" {
		return RetryResult{}, core.Invalid("The run hasn't ended.")
	}
	k := kinds[r.Kind()]
	if k.again == nil {
		return RetryResult{}, core.Invalid("This run's work can't be started again.")
	}
	return k.again(s, ctx, by, r)
}
