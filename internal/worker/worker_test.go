package worker_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/testdb"
	"zunft/internal/worker"
)

// The heartbeat runs as a periodic River job on start, so a fresh worker shows up as alive.
func TestHeartbeatJob(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	go func() {
		done <- worker.Run(ctx, pool, worker.Deps{Core: c, Memory: mem, Version: "test", Log: slog.Default()})
	}()

	deadline := time.Now().Add(30 * time.Second)
	for {
		st, err := c.WorkerStatus(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if st.Alive {
			if st.Version != "test" {
				t.Errorf("version = %q, want test", st.Version)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no heartbeat within 30 s")
		}
		time.Sleep(200 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("worker did not stop cleanly: %v", err)
	}
}
