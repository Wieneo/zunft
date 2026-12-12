// Package core holds Zunft's domain logic on top of the database. The skeleton covers users,
// the audit log and worker status; work items, runs, the outbox and the rest follow.
package core

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/db/dbq"
)

type Core struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	log  *slog.Logger
}

func New(pool *pgxpool.Pool, log *slog.Logger) *Core {
	return &Core{pool: pool, q: dbq.New(pool), log: log}
}

// inTx runs fn in a transaction, so a change and its audit entry are written together.
func (c *Core) inTx(ctx context.Context, fn func(q *dbq.Queries) error) error {
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		return fn(c.q.WithTx(tx))
	})
}

// NotFound turns a query's "no rows" into ErrNotFound and leaves other errors as they are.
func NotFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
