package worker_test

import (
	"context"
	"log/slog"
	"os/exec"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/runs"
	"zunft/internal/testdb"
	"zunft/internal/worker"
)

// What follows a run's end is a job queued with the end itself, whoever ends the run. Here a
// person cancels the Architect's run before any worker watches it, and the design it was to draft
// fails all the same instead of staying "drafting" for good.
func TestRunEndedFollowsUp(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	if err != nil {
		t.Fatal(err)
	}
	insert, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "kubernetes", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, Architect: architect.Config{Timeout: time.Hour}}, worker.RunQueue{Client: insert}, slog.Default())
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	repo, err := svc.Runs.AddRepo(ctx, u, runs.RepoInput{Name: "demo", Remote: dir})
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.Architect.CreateDesign(ctx, u, architect.DesignCreate{RepoID: repo.ID, Title: "Verify webhook signatures"})
	if err != nil || d.Status != enum.DesignDrafting || d.LatestRun == nil {
		t.Fatalf("design = %+v, %v", d, err)
	}
	if _, err := svc.Runs.Cancel(ctx, u, d.LatestRun.ID); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'run_ended'`).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("cancelling a run queues what follows its end: %d jobs, %v", queued, err)
	}

	e := &env{pool: pool, core: c, mem: memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default()), svc: svc, kube: &kube{}}
	done := make(chan error, 1)
	wctx, stop := context.WithCancel(ctx)
	go func() {
		done <- worker.Run(wctx, pool, worker.Deps{
			Core: e.core, Memory: e.mem, Set: svc, Backend: e.kube, RunWorkers: 1, Version: "test", Log: slog.Default(),
			ApplyDesign: (&architect.Recorder{Designs: svc.Architect, Log: slog.Default()}).Record,
		})
	}()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("the worker didn't stop cleanly: %v", err)
		}
	}()
	waitFor(t, "the design to fail", func() bool {
		got, err := svc.Architect.Design(ctx, d.ID)
		return err == nil && got.Status == enum.DesignFailed
	})
}
