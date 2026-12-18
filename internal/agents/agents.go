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

// Config is the settings of the runs core and of each agent: what every run shares, and what
// only one agent's runs need, which that agent's package declares and reads.
type Config struct {
	Runs      runs.Config
	Indexer   indexer.Config
	Audit     audit.Config
	Compactor compactor.Config
	Architect architect.Config
	Engineer  engineer.Config
	QA        qa.Config
}

// New makes the runs core and every agent's service on it. Each service registers the work of
// its kinds of run with the core, with the limits from its own settings. An agent that builds on
// another gets it: the Engineer on dependency requests, the Architect on the Engineer, whose
// tickets an approved design becomes.
func New(pool *pgxpool.Pool, cfg Config, queue Queue, log *slog.Logger) Set {
	rs := runs.New(pool, cfg.Runs, queue, log)
	deps := dependencies.New(pool, rs, log)
	// QA's review of one of Zunft's own changes is a kind of the Engineer's package, with QA's
	// time limit unless it has one of its own.
	if cfg.Engineer.ReviewTimeout <= 0 {
		cfg.Engineer.ReviewTimeout = cfg.QA.Timeout
	}
	eng := engineer.New(pool, rs, cfg.Engineer, deps, queue, log)
	return Set{
		Runs:         rs,
		Indexer:      indexer.New(pool, rs, cfg.Indexer),
		Audit:        audit.New(pool, rs, cfg.Audit),
		Compactor:    compactor.New(pool, rs, cfg.Compactor),
		Architect:    architect.New(pool, rs, cfg.Architect, eng),
		Engineer:     eng,
		QA:           qa.New(pool, rs, cfg.QA, queue),
		Dependencies: deps,
	}
}
