package worker_test

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"zunft/internal/core"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/runs"
	"zunft/internal/sandbox"
	"zunft/internal/testdb"
	"zunft/internal/worker"
)

// kube stands in for the Kubernetes backend: a run is a Job that outlives the worker waiting for
// it. Waits end when the test sends the runner's result.
type kube struct {
	mu      sync.Mutex
	started chan uuid.UUID
	result  chan error
	stops   int
}

func (k *kube) Name() string { return "kubernetes" }
func (k *kube) Run(context.Context, sandbox.Spec) (string, error) {
	return "", errors.New("not used: kubernetes is resumable")
}
func (k *kube) Start(_ context.Context, s sandbox.Spec, _ time.Time) error {
	k.started <- s.RunID
	return nil
}
func (k *kube) Wait(ctx context.Context, _ uuid.UUID) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-k.result:
		return "runner output", err
	}
}
func (k *kube) Stop(uuid.UUID) {
	k.mu.Lock()
	k.stops++
	k.mu.Unlock()
}
func (k *kube) stopped() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stops
}

type noQueue struct{}

func (noQueue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error            { return nil }
func (noQueue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (noQueue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

type env struct {
	pool *pgxpool.Pool
	core *core.Core
	mem  *memory.Service
	svc  *runs.Service
	kube *kube
	user core.User
	repo runs.Repo
}

func setup(t *testing.T) *env {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	if err != nil {
		t.Fatal(err)
	}
	svc := runs.New(pool, runs.Config{Backend: "kubernetes", Harness: "crush", TokenBudget: 1000, EngineerTimeout: time.Hour, AllowLocalRepos: true}, noQueue{}, slog.Default())
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	repo, err := svc.AddRepo(t.Context(), u, runs.RepoInput{Name: "demo", Remote: dir})
	if err != nil {
		t.Fatal(err)
	}
	return &env{pool: pool, core: c, mem: memory.New(pool, memorytest.New(), time.Hour, slog.Default()), svc: svc,
		kube: &kube{started: make(chan uuid.UUID, 4), result: make(chan error, 4)}, user: u, repo: repo}
}

// worker starts a worker process; stop stops it as Kubernetes would.
func (e *env) worker(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- worker.Run(ctx, e.pool, worker.Deps{Core: e.core, Memory: e.mem, Runs: e.svc, Backend: e.kube, RunWorkers: 2, Version: "test", Log: slog.Default()})
	}()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the worker didn't stop cleanly: %v", err)
		}
	}
}

func (e *env) ticket(t *testing.T) uuid.UUID {
	t.Helper()
	wi, err := e.svc.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	return wi.LatestRun.ID
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited 30 s for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (e *env) status(t *testing.T, id uuid.UUID) runs.Run {
	t.Helper()
	r, err := e.svc.Run(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A worker that stops hands its running run over: the run goes on, and the next worker watches it
// to its end.
func TestWorkerHandsRunsOver(t *testing.T) {
	e := setup(t)
	id := e.ticket(t)
	insert, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stop := e.worker(t)
	if _, err := insert.Insert(t.Context(), worker.RunArgs{RunID: id}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.kube.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the run didn't start")
	}
	stop()

	r := e.status(t, id)
	if r.Status != "running" || e.kube.stopped() != 0 {
		t.Fatalf("after its worker stopped, the run must go on: %s, %d stops", r.Status, e.kube.stopped())
	}
	var lapsed bool
	var watches int
	if err := e.pool.QueryRow(t.Context(), `SELECT supervised_until < now() FROM runs WHERE id = $1`, id).Scan(&lapsed); err != nil || !lapsed {
		t.Errorf("the lease must be released: %v, %v", lapsed, err)
	}
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'run_watch' AND state = 'available'`).Scan(&watches); err != nil || watches != 1 {
		t.Errorf("a watch job for the next worker: %d, %v", watches, err)
	}

	stop = e.worker(t)
	defer stop()
	waitFor(t, "the next worker to take the run over", func() bool {
		var mine bool
		_ = e.pool.QueryRow(t.Context(), `SELECT supervised_until > now() FROM runs WHERE id = $1`, id).Scan(&mine)
		return mine
	})
	e.kube.result <- errors.New("the runner exited with 1")
	waitFor(t, "the run's end", func() bool { return e.status(t, id).Status != "running" })
	if r := e.status(t, id); r.Status != "failed" || !strings.Contains(r.Error, "exited with 1") || e.kube.stopped() != 1 {
		t.Errorf("the next worker records the end: %s %q, %d stops", r.Status, r.Error, e.kube.stopped())
	}
}

// A run whose worker died (its lease lapsed) is taken over by a worker's regular check.
func TestWorkerAdoptsOrphanedRuns(t *testing.T) {
	e := setup(t)
	id := e.ticket(t)
	if _, _, err := e.svc.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.svc.ClaimSupervision(t.Context(), id, "dead-worker", time.Minute); err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	if ok, _ := e.svc.ClaimSupervision(t.Context(), id, "other-worker", time.Minute); ok {
		t.Error("a lease held by another worker can't be claimed")
	}
	if ids, _ := e.svc.RunsToAdopt(t.Context(), 10); len(ids) != 0 {
		t.Errorf("a held lease isn't adopted: %v", ids)
	}
	// The worker died: its lease lapses.
	if _, err := e.pool.Exec(t.Context(), `UPDATE runs SET supervised_until = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if ids, _ := e.svc.RunsToAdopt(t.Context(), 10); len(ids) != 1 || ids[0] != id {
		t.Errorf("a lapsed lease is adopted: %v", ids)
	}

	stop := e.worker(t)
	defer stop()
	waitFor(t, "a worker to adopt the run", func() bool {
		var sup string
		_ = e.pool.QueryRow(t.Context(), `SELECT supervisor FROM runs WHERE id = $1 AND supervised_until > now()`, id).Scan(&sup)
		return sup != "" && sup != "dead-worker"
	})
	e.kube.result <- nil // the runner ended without submitting
	waitFor(t, "the run's end", func() bool { return e.status(t, id).Status != "running" })
	if r := e.status(t, id); r.Status != "failed" || !strings.Contains(r.Error, "without submitting") || e.kube.stopped() != 1 {
		t.Errorf("the adopting worker records the end: %s %q, %d stops", r.Status, r.Error, e.kube.stopped())
	}
}
