// Package agentstest sets up what the agents' integration tests share: a database, a person, a
// repository, the agents on a queue that records instead of working, and the steps a worker
// would do in between.
package agentstest

import (
	"context"
	"log/slog"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/audit"
	"zunft/internal/compactor"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/indexer"
	"zunft/internal/qa"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

// Queue records what would be queued: the runs, the checks of change sets, and the starts of
// reviews.
type Queue struct {
	runstest.NoQueue
	mu     sync.Mutex
	IDs    []uuid.UUID
	Checks []uuid.UUID
	Starts []ReviewStart
}

// ReviewStart is a review the worker would plan and start.
type ReviewStart struct {
	Request, User uuid.UUID
	Since         time.Time
}

func (q *Queue) EnqueueRun(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.IDs = append(q.IDs, id)
	return nil
}

func (q *Queue) EnqueueChangeSetCheck(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.Checks = append(q.Checks, id)
	return nil
}

func (q *Queue) EnqueueReviewStart(_ context.Context, _ pgx.Tx, rr, user uuid.UUID, since time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.Starts = append(q.Starts, ReviewStart{rr, user, since})
	return nil
}

// Env is a test's Zunft: the agents, their database and queue, a person and her repository.
type Env struct {
	agents.Set
	Pool  *pgxpool.Pool
	Queue *Queue
	User  core.User
	Repo  runs.Repo
}

// Setup makes an Env whose runs have the given token budget.
func Setup(t *testing.T, budget int) *Env {
	t.Helper()
	return SetupWith(t, budget, func(*agents.Config) {})
}

// SetupWith is Setup with the configuration changed first.
func SetupWith(t *testing.T, budget int, change func(*agents.Config)) *Env {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	if err != nil {
		t.Fatal(err)
	}
	q := &Queue{}
	cfg := agents.Config{
		Runs: runs.Config{
			Backend: "process", Harness: "opencode", TokenBudget: budget, GitAuthorName: "Zunft", GitAuthorEmail: "zunft@localhost",
			AllowLocalRepos: true, Model: "qwen", ContextWindow: 32000,
		},
		Indexer:   indexer.Config{Timeout: 30 * time.Minute},
		Audit:     audit.Config{Timeout: 45 * time.Minute},
		Compactor: compactor.Config{Timeout: 45 * time.Minute},
		Engineer:  engineer.Config{Timeout: 30 * time.Minute, MaxChangeSetBytes: 1 << 20},
		QA:        qa.Config{Timeout: 15 * time.Minute, MaxParts: 10, Parallel: 3, SplitTokenBudget: 10_000_000},
	}
	change(&cfg)
	set := agents.New(pool, cfg, q, slog.Default())
	repo, err := set.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "demo", Remote: GitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	return &Env{Set: set, Pool: pool, Queue: q, User: u, Repo: repo}
}

// GitRepo makes a repository with one commit on main.
func GitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"},
		{"commit", "-q", "--allow-empty", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

// StartReviews does what the worker does with the review starts queued so far, without a plan:
// one run each.
func (e *Env) StartReviews(t *testing.T) {
	t.Helper()
	e.Queue.mu.Lock()
	starts := e.Queue.Starts
	e.Queue.Starts = nil
	e.Queue.mu.Unlock()
	for _, s := range starts {
		if err := e.QA.StartReview(t.Context(), s.Request, s.User, s.Since, nil); err != nil {
			t.Fatal(err)
		}
		// Twice, as a retried job would: the review starts once.
		if err := e.QA.StartReview(t.Context(), s.Request, s.User, s.Since, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// Request asks for a review of a branch and starts it.
func (e *Env) Request(t *testing.T) qa.ReviewRequest {
	t.Helper()
	rr, err := e.QA.CreateReviewRequest(t.Context(), e.User, qa.ReviewRequestInput{
		RepoID: e.Repo.ID, Title: "Add Median", Base: "main", Head: "add-median",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rr.LatestRun != nil || rr.Split != nil {
		t.Fatalf("the worker plans a review; creating the request starts nothing: %+v", rr)
	}
	e.StartReviews(t)
	rr, err = e.QA.ReviewRequest(t.Context(), rr.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rr
}

// EngineerRun starts an Engineer run on a new ticket.
func (e *Env) EngineerRun(t *testing.T, title string) runs.Run {
	t.Helper()
	wi, err := e.Engineer.CreateWorkItem(t.Context(), e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: title, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	return run
}
