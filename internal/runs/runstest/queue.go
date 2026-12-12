// Package runstest has what tests of code built on runs share.
package runstest

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// NoQueue takes every job the services queue and starts none: it stands in for the worker's
// queue (runs.Enqueuer, runs.DependencyQueue, outbox.Enqueuer). A test that looks at what was
// queued embeds it and records the jobs it cares about.
type NoQueue struct{}

func (NoQueue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error             { return nil }
func (NoQueue) EnqueueRunEnded(context.Context, pgx.Tx, uuid.UUID) error        { return nil }
func (NoQueue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error  { return nil }
func (NoQueue) EnqueueOutbox(context.Context, pgx.Tx, uuid.UUID) error          { return nil }
func (NoQueue) EnqueueDependencyCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (NoQueue) EnqueueDependencyFetch(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (NoQueue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}
