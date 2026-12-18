package engineer

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/pipeline"
)

// QA starts on a case's changes together (D113). A case's tasks are the parts of one change, one
// for each repository it touches (D112): reviewed one by one as each Engineer finishes, QA never
// sees whether they fit, and a part that fails leaves the others reviewed, acked and pushed as
// half a change. So a checked change waits in review until no task of its case is still being
// implemented; a task that needed no change counts as finished. Then QA is queued on all of them.
// A review that has started goes on whatever happens next: a task added later, such as a
// follow-up, or a change QA sends back to the Engineer, only holds back the reviews that haven't.
// Whether a task is still being implemented is what the board shows of it: both ask
// pipeline.Task.

// StartReviews queues QA on the case's checked changes that wait for it, when none of the case's
// tasks is still being implemented. It returns how many reviews it started.
func (s *Service) StartReviews(ctx context.Context, caseID uuid.UUID) (int, error) {
	if !s.QABeforeAck() {
		return 0, nil
	}
	started := 0
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		started = 0
		if _, err := q.LockCase(ctx, caseID); err != nil {
			return core.NotFound(err)
		}
		tasks, err := s.CaseTasks(ctx, q, caseID)
		if err != nil || !pipeline.ReviewsMayStart(tasks) {
			return err
		}
		ids, err := q.ChangeSetsAwaitingReview(ctx, caseID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			cs, err := q.GetChangeSet(ctx, id)
			if err != nil {
				return err
			}
			if _, err := s.insertChangeSetQA(ctx, tx, q, cs); err != nil {
				return err
			}
			started++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return started, nil
}

// StartWaitingReviews looks at every case with a checked change QA hasn't started on: the
// worker's backstop for a case whose last task left Implement without that starting them.
func (s *Service) StartWaitingReviews(ctx context.Context) (int, error) {
	ids, err := s.q.CasesAwaitingReview(ctx)
	if err != nil {
		return 0, err
	}
	started := 0
	for _, id := range ids {
		n, err := s.StartReviews(ctx, id)
		if err != nil {
			return started, err
		}
		started += n
	}
	return started, nil
}

// reviewsMayStart starts the reviews of a work item's case, after one of its tasks left
// Implement. A failure here is left to the backstop.
func (s *Service) reviewsMayStart(ctx context.Context, workItem uuid.UUID) int {
	wi, err := s.q.GetWorkItem(ctx, workItem)
	if err != nil {
		return 0
	}
	n, err := s.StartReviews(ctx, wi.CaseID)
	if err != nil {
		s.log.Warn("qa: start the case's reviews", "case", wi.CaseID, "err", err)
	}
	return n
}
