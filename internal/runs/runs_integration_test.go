package runs_test

import (
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

// queue records the runs that would be started.
type queue struct {
	runstest.NoQueue
	mu     sync.Mutex
	ids    []uuid.UUID
	checks []uuid.UUID
	starts []reviewStart
}

type reviewStart struct {
	request, user uuid.UUID
	since         time.Time
}

func (q *queue) EnqueueReviewStart(_ context.Context, _ pgx.Tx, rr, user uuid.UUID, since time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.starts = append(q.starts, reviewStart{rr, user, since})
	return nil
}

// startReviews does what the worker does with the review starts queued so far, without a plan:
// one run each.
func (e *env) startReviews(t *testing.T) {
	t.Helper()
	e.queue.mu.Lock()
	starts := e.queue.starts
	e.queue.starts = nil
	e.queue.mu.Unlock()
	for _, s := range starts {
		if err := e.svc.Runs.StartReview(t.Context(), s.request, s.user, s.since, nil); err != nil {
			t.Fatal(err)
		}
		// Twice, as a retried job would: the review starts once.
		if err := e.svc.Runs.StartReview(t.Context(), s.request, s.user, s.since, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func (q *queue) EnqueueChangeSetCheck(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.checks = append(q.checks, id)
	return nil
}

func (q *queue) EnqueueRun(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ids = append(q.ids, id)
	return nil
}

// gitRepo makes a repository with one commit on main.
func gitRepo(t *testing.T) string {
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

type env struct {
	pool  *pgxpool.Pool
	svc   agents.Set
	queue *queue
	user  core.User
	repo  runs.Repo
}

func setup(t *testing.T, budget int) *env {
	t.Helper()
	return setupWith(t, budget, func(*runs.Config) {})
}

// setupWith is setup with the configuration changed first.
func setupWith(t *testing.T, budget int, change func(*runs.Config)) *env {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	if err != nil {
		t.Fatal(err)
	}
	q := &queue{}
	cfg := runs.Config{
		Backend: "process", Harness: "crush", TokenBudget: budget, QATimeout: 15 * time.Minute,
		EngineerTimeout: 30 * time.Minute, MaxChangeSetBytes: 1 << 20, GitAuthorName: "Zunft", GitAuthorEmail: "zunft@localhost",
		AllowLocalRepos: true, Model: "qwen", ContextWindow: 32000,
	}
	change(&cfg)
	svc := agents.New(pool, cfg, q, slog.Default())
	repo, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "demo", Remote: gitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	return &env{pool: pool, svc: svc, queue: q, user: u, repo: repo}
}

func (e *env) request(t *testing.T) runs.ReviewRequest {
	t.Helper()
	rr, err := e.svc.Runs.CreateReviewRequest(t.Context(), e.user, runs.ReviewRequestInput{
		RepoID: e.repo.ID, Title: "Add Median", Base: "main", Head: "add-median",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rr.LatestRun != nil || rr.Split != nil {
		t.Fatalf("the worker plans a review; creating the request starts nothing: %+v", rr)
	}
	e.startReviews(t)
	rr, err = e.svc.Runs.ReviewRequest(t.Context(), rr.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rr
}

func TestRepos(t *testing.T) {
	e := setup(t, 1000)
	for _, in := range []runs.RepoInput{
		{Name: "../etc", Remote: "https://example.com/x.git"},
		{Name: "demo2", Remote: "ftp://example.com/x"},
		{Name: "demo3", Remote: "/no/such/repository"},
		{Name: "demo", Remote: "https://example.com/demo.git"}, // the name exists
	} {
		if _, err := e.svc.Runs.AddRepo(t.Context(), e.user, in); err == nil {
			t.Errorf("AddRepo(%+v) must fail", in)
		}
	}
	if _, err := e.svc.Runs.AddRepo(t.Context(), e.user, runs.RepoInput{Name: "example-org/billing-api", Remote: "https://github.com/example-org/billing-api"}); err != nil {
		t.Errorf("an https remote must work: %v", err)
	}
}

func TestLocalReposOnlyWhenAllowed(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, runs.Config{TokenBudget: 1}, &queue{}, slog.Default())
	if _, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "demo", Remote: gitRepo(t)}); err == nil {
		t.Error("a local path must be refused unless local repositories are allowed")
	}
}

func TestRunLifecycle(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	if _, err := e.svc.Runs.CreateReviewRequest(ctx, e.user, runs.ReviewRequestInput{
		RepoID: e.repo.ID, Title: "x", Base: "--upload-pack=touch /tmp/pwned", Head: "main",
	}); err == nil {
		t.Fatal("a ref that looks like an option must be refused")
	}

	rr := e.request(t)
	if rr.LatestRun == nil || rr.LatestRun.Status != "queued" || len(e.queue.ids) != 1 || e.queue.ids[0] != rr.LatestRun.ID {
		t.Fatalf("a review request must queue a QA run: %+v, queued %v", rr.LatestRun, e.queue.ids)
	}
	runID := rr.LatestRun.ID
	if _, err := e.svc.Runs.ActiveRunForToken(ctx, "zrt_nothing"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("unknown token: %v", err)
	}

	run, token, err := e.svc.Runs.Start(ctx, runID)
	if err != nil || run.Status != "running" || !strings.HasPrefix(token, runs.TokenPrefix) {
		t.Fatalf("start: %+v %q %v", run, token, err)
	}
	if _, _, err := e.svc.Runs.Start(ctx, runID); err == nil {
		t.Error("a run starts once")
	}
	got, err := e.svc.Runs.ActiveRunForToken(ctx, token)
	if err != nil || got.ID != runID {
		t.Fatalf("token of a running run: %+v %v", got, err)
	}
	b, err := e.svc.Runs.Briefing(ctx, run)
	if err != nil || b.Repo != "demo" || b.Base != "main" || b.Head != "add-median" || !strings.Contains(b.Prompt, "Add Median") || !strings.Contains(b.Prompt, "zunft-base") {
		t.Fatalf("briefing: %+v %v", b, err)
	}

	// Budget: the run may call the model until its tokens are used up.
	if ok, _ := e.svc.Runs.BudgetLeft(ctx, runID); !ok {
		t.Error("a new run has budget left")
	}
	if err := e.svc.Runs.Charge(ctx, runID, 1000); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.svc.Runs.BudgetLeft(ctx, runID); ok {
		t.Error("a run that used its budget must get no more model calls")
	}

	// Submitting: every problem at once, then once only.
	err = func() error {
		_, err := e.svc.Runs.SubmitReview(ctx, run, runs.ReviewInput{Verdict: "maybe", Comments: []runs.Comment{{Path: "/etc/passwd", Severity: "huge"}}})
		return err
	}()
	if err == nil || !strings.Contains(err.Error(), "verdict") || !strings.Contains(err.Error(), "summary") || !strings.Contains(err.Error(), "comment 1: path") {
		t.Fatalf("an invalid review must list its problems: %v", err)
	}
	in := runs.ReviewInput{Verdict: "request_changes", Summary: "Average lost its empty check.", Comments: []runs.Comment{
		{Path: "stats/stats.go", Line: 13, Severity: "major", Body: "Return ErrEmpty for empty input again."},
	}}
	if _, err := e.svc.Runs.SubmitReview(ctx, run, in); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.SubmitReview(ctx, run, in); !errors.Is(err, runs.ErrAlreadySubmitted) {
		t.Errorf("a second submit: %v", err)
	}
	rr, _ = e.svc.Runs.ReviewRequest(ctx, rr.ID)
	if rr.Review == nil || rr.Review.Verdict != "request_changes" || len(rr.Review.Comments) != 1 {
		t.Errorf("review on the request: %+v", rr.Review)
	}

	// After the run ends, its token is worthless.
	if _, err := e.svc.Runs.Finish(ctx, runID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.ActiveRunForToken(ctx, token); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("token of a finished run: %v", err)
	}
	if r, _ := e.svc.Runs.Finish(ctx, runID, "failed", "late"); r.Status != "succeeded" {
		t.Errorf("an ended run keeps its outcome, got %s", r.Status)
	}
}

// Transcripts are kept 90 days (D25): older events go, the run and newer events stay.
func TestPruneTranscripts(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	rr := e.request(t)
	run, _, err := e.svc.Runs.Start(ctx, rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Runs.Note(ctx, run.ID, "old")
	if _, err := e.pool.Exec(ctx, "UPDATE run_events SET at = now() - interval '91 days' WHERE run_id = $1", run.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Runs.Note(ctx, run.ID, "new")
	n, err := e.svc.Runs.PruneTranscripts(ctx, time.Now().Add(-runs.TranscriptRetention))
	if err != nil || n != 1 {
		t.Fatalf("pruned %d events, %v; want the one old event", n, err)
	}
	events, err := e.svc.Runs.Events(ctx, run.ID, 0, 100)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0].Data), "new") {
		t.Fatalf("events after pruning = %+v, %v", events, err)
	}
	if _, err := e.svc.Runs.Run(ctx, run.ID); err != nil {
		t.Errorf("the run is gone with its transcript: %v", err)
	}
}

func TestCancelAndExpire(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	run, token, err := e.svc.Runs.Start(ctx, e.request(t).LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.svc.Runs.Cancel(ctx, e.user, run.ID); err != nil || r.Status != "cancelled" {
		t.Fatalf("cancel: %+v %v", r, err)
	}
	if _, err := e.svc.Runs.ActiveRunForToken(ctx, token); err == nil {
		t.Error("a cancelled run's token must stop working")
	}
	if _, err := e.svc.Runs.Cancel(ctx, e.user, run.ID); err == nil {
		t.Error("an ended run can't be cancelled")
	}

	// A run whose worker died is ended once its deadline passed.
	first := e.request(t)
	again, err := e.svc.Runs.ReviewAgain(ctx, e.user, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.startReviews(t)
	if again, _ = e.svc.Runs.ReviewRequest(ctx, again.ID); again.LatestRun == nil || again.LatestRun.ID == first.LatestRun.ID {
		t.Fatalf("reviewing again must start another run: %+v", again.LatestRun)
	}
	r2 := again.LatestRun
	// Waiting in the queue doesn't use up the time limit: a queued run past its first deadline
	// stays, and only one that waited a day is ended.
	if _, err := e.pool.Exec(ctx, "UPDATE runs SET deadline = now() - interval '1 minute' WHERE id = $1", r2.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.Runs.ExpireOverdue(ctx); err != nil || n != 0 {
		t.Fatalf("expired %d (%v), want none: the run is only queued", n, err)
	}
	if _, err := e.pool.Exec(ctx, "UPDATE runs SET created_at = now() - interval '25 hours' WHERE id = $1", r2.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.Runs.ExpireOverdue(ctx); err != nil || n != 1 {
		t.Fatalf("expired %d (%v), want 1", n, err)
	}
	if r, _ := e.svc.Runs.Run(ctx, r2.ID); r.Status != "timed_out" || !strings.Contains(r.Error, "a day") {
		t.Errorf("status = %s (%s), want timed_out after a day in the queue", r.Status, r.Error)
	}

	// A running run whose worker died is ended once its deadline passed.
	third, err := e.svc.Runs.ReviewAgain(ctx, e.user, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.startReviews(t)
	third, _ = e.svc.Runs.ReviewRequest(ctx, third.ID)
	r3, _, err := e.svc.Runs.Start(ctx, third.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, "UPDATE runs SET deadline = now() - interval '1 minute' WHERE id = $1", r3.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.svc.Runs.ExpireOverdue(ctx); err != nil || n != 1 {
		t.Fatalf("expired %d (%v), want 1", n, err)
	}
	if r, _ := e.svc.Runs.Run(ctx, r3.ID); r.Status != "timed_out" {
		t.Errorf("status = %s, want timed_out", r.Status)
	}
}

// A run's time limit counts from its start, and time its model calls wait for a slot moves the
// deadline, up to three times the limit (D84).
func TestRunDeadline(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	rr := e.request(t)
	queued := rr.LatestRun
	if queued.TimeLimitSeconds != 15*60 {
		t.Fatalf("time limit = %d s, want QATimeout", queued.TimeLimitSeconds)
	}
	// It waited in the queue for 10 minutes; its limit still counts from the start.
	if _, err := e.pool.Exec(ctx, "UPDATE runs SET created_at = now() - interval '10 minutes', deadline = now() + interval '5 minutes' WHERE id = $1", queued.ID); err != nil {
		t.Fatal(err)
	}
	run, _, err := e.svc.Runs.Start(ctx, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := run.Deadline.Sub(*run.StartedAt); got < 15*time.Minute-time.Second || got > 15*time.Minute+time.Second {
		t.Errorf("deadline %s after the start, want the 15 min limit", got)
	}
	if err := e.svc.Runs.ExtendDeadline(ctx, run.ID, 4*time.Minute); err != nil {
		t.Fatal(err)
	}
	moved, _ := e.svc.Runs.Run(ctx, run.ID)
	if got := moved.Deadline.Sub(run.Deadline); got < 4*time.Minute-time.Second || got > 4*time.Minute+time.Second {
		t.Errorf("deadline moved by %s, want the 4 minutes the call waited", got)
	}
	if err := e.svc.Runs.ExtendDeadline(ctx, run.ID, 10*time.Hour); err != nil {
		t.Fatal(err)
	}
	capped, _ := e.svc.Runs.Run(ctx, run.ID)
	if got := capped.Deadline.Sub(*capped.StartedAt); got < 45*time.Minute-time.Second || got > 45*time.Minute+time.Second {
		t.Errorf("deadline %s after the start, want at most three times the limit", got)
	}
	if !capped.LatestDeadline().Equal(capped.StartedAt.Add(45 * time.Minute)) {
		t.Errorf("LatestDeadline = %s", capped.LatestDeadline())
	}
}

// QA and Engineer runs may read the repositories related to theirs (D91): fixed when the run
// is created, in the briefing with the command that fetches each, and allowed by the git proxy.
func TestRunsReadNeighbours(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	web, err := e.svc.Runs.AddRepo(ctx, e.user, runs.RepoInput{Name: "web/checkout-web", Remote: gitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	e.svc.Runs.WithReads(func(_ context.Context, repo uuid.UUID, role string) ([]runs.ReadRepo, error) {
		asked = append(asked, role)
		if repo != e.repo.ID {
			return nil, nil
		}
		return []runs.ReadRepo{{ID: web.ID, Name: web.Name, Relation: "calls this repository"}}, nil
	})
	check := func(run runs.Run, want ...string) {
		t.Helper()
		if ok, _ := e.svc.Runs.MayFetch(ctx, run, web.ID); !ok {
			t.Errorf("%s run may fetch its neighbour", run.Role)
		}
		run, _, err := e.svc.Runs.Start(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.svc.Runs.Briefing(ctx, run)
		if err != nil || len(b.Reads) != 1 || b.Reads[0] != web.Name || !strings.Contains(b.Prompt, "## Related repositories") ||
			!strings.Contains(b.Prompt, `- web/checkout-web: calls this repository`) ||
			!strings.Contains(b.Prompt, "Checked out at `../neighbours/web/checkout-web`.") {
			t.Fatalf("%s briefing (%v, reads %v):\n%s", run.Role, err, b.Reads, b.Prompt)
		}
		for _, w := range want {
			if !strings.Contains(b.Prompt, w) {
				t.Errorf("%s briefing lacks %q", run.Role, w)
			}
		}
	}
	rr := e.request(t)
	check(*rr.LatestRun, "search their checkouts for where they use it", "check in their checkouts how they use it before you judge it")
	wi, err := e.svc.Runs.CreateWorkItem(ctx, e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	check(*wi.LatestRun, "your change must keep them working", "When one of them has to change with yours, change it too")
	if !slices.Equal(asked, []string{"qa", "engineer"}) {
		t.Errorf("asked for %v", asked)
	}
}

// ZUNFT_RUN_ROLES: only the named agents' runs start; asking for another is refused with why.
func TestRunRoles(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, runs.Config{Backend: "process", Harness: "crush", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{"compactor"}}, &queue{}, slog.Default())
	repo, err := svc.Runs.AddRepo(ctx, u, runs.RepoInput{Name: "demo", Remote: gitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Runs.RecordSync(ctx, repo.ID, strings.Repeat("a", 40), nil); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Runs.StartAudits(ctx, runs.AuditLimits{Refresh: time.Hour, Retry: runs.Retry{After: time.Hour, Times: 3}}); err != nil || n != 0 {
		t.Errorf("audits while only the Compactor may run: %d, %v", n, err)
	}
	if _, err := svc.Runs.AuditNow(ctx, u, repo.ID); err == nil || !strings.Contains(err.Error(), "Auditor runs are off") {
		t.Errorf("Audit now: %v", err)
	}
	if _, err := svc.Runs.CreateWorkItem(ctx, u, runs.WorkItemInput{RepoID: repo.ID, Title: "x", Start: true}); err == nil || !strings.Contains(err.Error(), "Engineer runs are off") {
		t.Errorf("an Engineer run: %v", err)
	}
	if _, err := svc.Compactor.QueueCompaction(ctx, u, repo.ID); err != nil {
		t.Errorf("the Compactor may run: %v", err)
	}
}
