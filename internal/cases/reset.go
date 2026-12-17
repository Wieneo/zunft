package cases

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// ResetConfirm is what the Danger zone's button must carry to reset the open cases: the exact
// words, typed by a person, so no script does it by accident.
const ResetConfirm = "reset all open cases"

// OpenCaseCount is how many open cases there are, for the Danger zone and the reset.
func (s *Service) OpenCaseCount(ctx context.Context) (int, error) {
	n, err := s.q.OpenCaseCount(ctx)
	return int(n), err
}

// ResetOpen deletes every open case and what belongs to it (D101): its tickets, their change
// sets, runs, decisions, reviews, designs and finding checks. Findings stay exactly as they
// are, so Zunft's normal fixer (D95) starts a fresh case for the still-eligible ones. It
// happens in one transaction; the count of the cases it removed is returned.
func (s *Service) ResetOpen(ctx context.Context, by core.User, confirm string) (int, error) {
	if confirm != ResetConfirm {
		return 0, core.Invalid(fmt.Sprintf("Type %s to reset the open cases.", ResetConfirm))
	}
	n, err := s.q.OpenCaseCount(ctx)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		steps := []func(context.Context, *dbq.Queries) error{
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetCancelRunningCaseRuns(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDetachCaseLlmCalls(ctx); return err },
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDetachCaseRuns(ctx); return err },
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseOutboxItems(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseDependencyRequests(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCasePullRequests(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDeleteCaseReviews(ctx); return err },
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseReviewParts(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseReviewSplits(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseChangeSets(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseDesignVersions(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDeleteCaseRuns(ctx); return err },
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseFindingChecks(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDeleteCaseDesigns(ctx); return err },
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDeleteCaseWorkItems(ctx); return err },
			func(ctx context.Context, q *dbq.Queries) error {
				_, err := q.ResetDeleteCaseReviewRequests(ctx)
				return err
			},
			func(ctx context.Context, q *dbq.Queries) error { _, err := q.ResetDeleteCaseRows(ctx); return err },
		}
		for _, step := range steps {
			if err := step(ctx, q); err != nil {
				return err
			}
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "case.reset", "", map[string]any{"count": n})
	})
	if err != nil {
		return 0, err
	}
	return int(n), nil
}
