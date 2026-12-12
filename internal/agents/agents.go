// Package agents puts Zunft's agents together: the runs core and the package of each agent,
// made in the order they build on each other. The server, the worker and the tests all get them
// from here, so each kind of run has its package wherever runs are used.
package agents

import (
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/compactor"
	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/indexer"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// Set is the runs core and the service of each agent. Its zero value has none: a server that only
// writes the API's description, a worker without agent runs.
type Set struct {
	Runs      *runs.Service
	Indexer   *indexer.Service
	Audit     *audit.Service
	Compactor *compactor.Service
	Architect *architect.Service
	Engineer  *engineer.Service
	QA        *qa.Service
	// Dependencies gets runs the dependencies they ask for (D99).
	Dependencies *dependencies.Service
}

// Queue starts the background work the agents ask for, each in the transaction that asks.
type Queue interface {
	runs.Enqueuer
	engineer.Queue
	qa.Queue
}

// New makes the runs core and every agent's service on it. Each service registers the work of
// its kinds of run with the core. An agent that builds on another gets it: the Engineer on
// dependency requests, the Architect on the Engineer, whose tickets an approved design becomes.
func New(pool *pgxpool.Pool, cfg runs.Config, queue Queue, log *slog.Logger) Set {
	rs := runs.New(pool, cfg, queue, log)
	deps := dependencies.New(pool, rs, log)
	eng := engineer.New(pool, rs, deps, queue, log)
	return Set{
		Runs:         rs,
		Indexer:      indexer.New(pool, rs),
		Audit:        audit.New(pool, rs),
		Compactor:    compactor.New(pool, rs),
		Architect:    architect.New(pool, rs, eng),
		Engineer:     eng,
		QA:           qa.New(pool, rs, queue),
		Dependencies: deps,
	}
}
