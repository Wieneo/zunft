package runs

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// ErrAlreadySubmitted: a run submits its result once.
var ErrAlreadySubmitted = errors.New("this run has submitted its result already")

// Submitted names a stored result for the audit log: the action, what it is about, and details.
type Submitted struct {
	Action string
	Target string
	Data   map[string]any
}

// Submit stores a run's result, once. It is the one way a result gets in: every agent's submit
// goes through it, so they all mean the same thing by "submitted".
//
// The run must be of one of the kinds; another run is refused. The run is marked submitted and
// store runs in one transaction, so a result is stored exactly when its run counts as submitted,
// and the audit log gets the entry store names. ErrAlreadySubmitted: the run submitted before.
func (s *Service) Submit(ctx context.Context, run Run, store func(tx pgx.Tx, q *dbq.Queries) (Submitted, error), kinds ...Kind) error {
	if !slices.Contains(kinds, run.Kind()) {
		return core.Forbidden("This run can't submit that: only " + RoleName(kinds[0].Role()) + " runs for it do.")
	}
	return dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		n, err := q.MarkRunSubmitted(ctx, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrAlreadySubmitted
		}
		done, err := store(tx, q)
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, run.Actor(), done.Action, done.Target, done.Data)
	})
}
