package core

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"zunft/internal/db/dbq"
)

// HeartbeatEvery is how often workers report; a worker counts as alive for three intervals.
const HeartbeatEvery = 30 * time.Second

// Heartbeat records that a worker process is alive.
func (c *Core) Heartbeat(ctx context.Context, workerID, version string, startedAt time.Time) error {
	return c.q.UpsertHeartbeat(ctx, dbq.UpsertHeartbeatParams{WorkerID: workerID, Version: version, StartedAt: startedAt})
}

// Forget removes a stopping worker's heartbeat, so it isn't counted while its successor runs.
func (c *Core) Forget(ctx context.Context, workerID string) error {
	return c.q.DeleteHeartbeat(ctx, workerID)
}

type WorkerStatus struct {
	Alive bool `json:"alive"`
	// Count is how many worker processes are alive.
	Count    int        `json:"count"`
	LastSeen *time.Time `json:"lastSeen,omitempty"`
	WorkerID string     `json:"workerId,omitempty"`
	Version  string     `json:"version,omitempty"`
}

// WorkerStatus reports the most recently seen worker.
func (c *Core) WorkerStatus(ctx context.Context) (WorkerStatus, error) {
	hb, err := c.q.LatestHeartbeat(ctx)
	if err != nil {
		if errors.Is(notFound(err), ErrNotFound) {
			return WorkerStatus{}, nil
		}
		return WorkerStatus{}, err
	}
	n, err := c.q.CountAliveWorkers(ctx, pgtype.Interval{Microseconds: (3 * HeartbeatEvery).Microseconds(), Valid: true})
	if err != nil {
		return WorkerStatus{}, err
	}
	return WorkerStatus{
		Count:    int(n),
		Alive:    time.Since(hb.SeenAt) < 3*HeartbeatEvery,
		LastSeen: &hb.SeenAt,
		WorkerID: hb.WorkerID,
		Version:  hb.Version,
	}, nil
}
