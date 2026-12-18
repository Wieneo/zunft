package runs_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/agents/agentstest"
	"zunft/internal/audit"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/qa"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

func TestRepos(t *testing.T) {
	e := setup(t, 1000)
	for _, in := range []runs.RepoInput{
		{Name: "../etc", Remote: "https://example.com/x.git"},
		{Name: "demo2", Remote: "ftp://example.com/x"},
		{Name: "demo3", Remote: "/no/such/repository"},
		{Name: "demo", Remote: "https://example.com/demo.git"}, // the name exists
	} {
		if _, err := e.Runs.AddRepo(t.Context(), e.User, in); err == nil {
			t.Errorf("AddRepo(%+v) must fail", in)
		}
	}
	if _, err := e.Runs.AddRepo(t.Context(), e.User, runs.RepoInput{Name: "example-org/billing-api", Remote: "https://github.com/example-org/billing-api"}); err != nil {
		t.Errorf("an https remote must work: %v", err)
	}
}

func TestLocalReposOnlyWhenAllowed(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1}}, &agentstest.Queue{}, slog.Default())
	if _, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "demo", Remote: agentstest.GitRepo(t)}); err == nil {
		t.Error("a local path must be refused unless local repositories are allowed")
	}
}

func TestRunLifecycle(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	if _, err := e.QA.CreateReviewRequest(ctx, e.User, qa.ReviewRequestInput{
		RepoID: e.Repo.ID, Title: "x", Base: "--upload-pack=touch /tmp/pwned", Head: "main",
	}); err == nil {
		t.Fatal("a ref that looks like an option must be refused")
	}

	rr := e.Request(t)
	if rr.LatestRun == nil || rr.LatestRun.Status != enum.RunQueued || len(e.Queue.IDs) != 1 || e.Queue.IDs[0] != rr.LatestRun.ID {
		t.Fatalf("a review request must queue a QA run: %+v, queued %v", rr.LatestRun, e.Queue.IDs)
	}
	runID := rr.LatestRun.ID
	if _, err := e.Runs.ActiveRunForToken(ctx, "zrt_nothing"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("unknown token: %v", err)
	}

	run, token, err := e.Runs.Start(ctx, runID)
	if err != nil || run.Status != enum.RunRunning || !strings.HasPrefix(token, runs.TokenPrefix) {
		t.Fatalf("start: %+v %q %v", run, token, err)
	}
	if _, _, err := e.Runs.Start(ctx, runID); err == nil {
		t.Error("a run starts once")
	}
	got, err := e.Runs.ActiveRunForToken(ctx, token)
	if err != nil || got.ID != runID {
		t.Fatalf("token of a running run: %+v %v", got, err)
	}
	b, err := e.Runs.Briefing(ctx, run)
	if err != nil || b.Repo != "demo" || b.Base != "main" || b.Head != "add-median" || !strings.Contains(b.Prompt, "Add Median") || !strings.Contains(b.Prompt, "zunft-base") {
		t.Fatalf("briefing: %+v %v", b, err)
	}

	// Budget: the run may call the model until its tokens are used up.
	if ok, _ := e.Runs.BudgetLeft(ctx, runID); !ok {
		t.Error("a new run has budget left")
	}
	if err := e.Runs.Charge(ctx, runID, 1000); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.Runs.BudgetLeft(ctx, runID); ok {
		t.Error("a run that used its budget must get no more model calls")
	}

	// Submitting: every problem at once, then once only.
	err = func() error {
		_, err := e.QA.SubmitReview(ctx, run, qa.ReviewInput{Verdict: "maybe", Comments: []qa.Comment{{Path: "/etc/passwd", Severity: "huge"}}})
		return err
	}()
	if err == nil || !strings.Contains(err.Error(), "verdict") || !strings.Contains(err.Error(), "summary") || !strings.Contains(err.Error(), "comment 1: path") {
		t.Fatalf("an invalid review must list its problems: %v", err)
	}
	in := qa.ReviewInput{Verdict: "request_changes", Summary: "Average lost its empty check.", Comments: []qa.Comment{
		{Path: "stats/stats.go", Line: 13, Severity: "major", Body: "Return ErrEmpty for empty input again."},
	}}
	if _, err := e.QA.SubmitReview(ctx, run, in); err != nil {
		t.Fatal(err)
	}
	if _, err := e.QA.SubmitReview(ctx, run, in); !errors.Is(err, runs.ErrAlreadySubmitted) {
		t.Errorf("a second submit: %v", err)
	}
	rr, _ = e.QA.ReviewRequest(ctx, rr.ID)
	if rr.Review == nil || rr.Review.Verdict != "request_changes" || len(rr.Review.Comments) != 1 {
		t.Errorf("review on the request: %+v", rr.Review)
	}

	// After the run ends, its token is worthless.
	if _, err := e.Runs.Finish(ctx, runID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.ActiveRunForToken(ctx, token); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("token of a finished run: %v", err)
	}
	if r, _ := e.Runs.Finish(ctx, runID, enum.RunFailed, "late"); r.Status != enum.RunSucceeded {
		t.Errorf("an ended run keeps its outcome, got %s", r.Status)
	}
}

// Transcripts are kept 90 days (D25): older events go, the run and newer events stay.
func TestPruneTranscripts(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	rr := e.Request(t)
	run, _, err := e.Runs.Start(ctx, rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.Runs.Note(ctx, run.ID, "old")
	if _, err := e.Pool.Exec(ctx, "UPDATE run_events SET at = now() - interval '91 days' WHERE run_id = $1", run.ID); err != nil {
		t.Fatal(err)
	}
	e.Runs.Note(ctx, run.ID, "new")
	n, err := e.Runs.PruneTranscripts(ctx, time.Now().Add(-runs.TranscriptRetention))
	if err != nil || n != 1 {
		t.Fatalf("pruned %d events, %v; want the one old event", n, err)
	}
	events, err := e.Runs.Events(ctx, run.ID, 0, 100)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0].Data), "new") {
		t.Fatalf("events after pruning = %+v, %v", events, err)
	}
	if _, err := e.Runs.Run(ctx, run.ID); err != nil {
		t.Errorf("the run is gone with its transcript: %v", err)
	}
}

func TestCancelAndExpire(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	run, token, err := e.Runs.Start(ctx, e.Request(t).LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.Runs.Cancel(ctx, e.User, run.ID); err != nil || r.Status != enum.RunCancelled {
		t.Fatalf("cancel: %+v %v", r, err)
	}
	if _, err := e.Runs.ActiveRunForToken(ctx, token); err == nil {
		t.Error("a cancelled run's token must stop working")
	}
	if _, err := e.Runs.Cancel(ctx, e.User, run.ID); err == nil {
		t.Error("an ended run can't be cancelled")
	}

	// A run whose worker died is ended once its deadline passed.
	first := e.Request(t)
	again, err := e.QA.ReviewAgain(ctx, e.User, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.StartReviews(t)
	if again, _ = e.QA.ReviewRequest(ctx, again.ID); again.LatestRun == nil || again.LatestRun.ID == first.LatestRun.ID {
		t.Fatalf("reviewing again must start another run: %+v", again.LatestRun)
	}
	r2 := again.LatestRun
	// Waiting in the queue doesn't use up the time limit: a queued run past its first deadline
	// stays, and only one that waited a day is ended.
	if _, err := e.Pool.Exec(ctx, "UPDATE runs SET deadline = now() - interval '1 minute' WHERE id = $1", r2.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Runs.ExpireOverdue(ctx); err != nil || n != 0 {
		t.Fatalf("expired %d (%v), want none: the run is only queued", n, err)
	}
	if _, err := e.Pool.Exec(ctx, "UPDATE runs SET created_at = now() - interval '25 hours' WHERE id = $1", r2.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Runs.ExpireOverdue(ctx); err != nil || n != 1 {
		t.Fatalf("expired %d (%v), want 1", n, err)
	}
	if r, _ := e.Runs.Run(ctx, r2.ID); r.Status != enum.RunTimedOut || !strings.Contains(r.Error, "a day") {
		t.Errorf("status = %s (%s), want timed_out after a day in the queue", r.Status, r.Error)
	}

	// A running run whose worker died is ended once its deadline passed.
	third, err := e.QA.ReviewAgain(ctx, e.User, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.StartReviews(t)
	third, _ = e.QA.ReviewRequest(ctx, third.ID)
	r3, _, err := e.Runs.Start(ctx, third.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Pool.Exec(ctx, "UPDATE runs SET deadline = now() - interval '1 minute' WHERE id = $1", r3.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Runs.ExpireOverdue(ctx); err != nil || n != 1 {
		t.Fatalf("expired %d (%v), want 1", n, err)
	}
	if r, _ := e.Runs.Run(ctx, r3.ID); r.Status != enum.RunTimedOut {
		t.Errorf("status = %s, want timed_out", r.Status)
	}
}

// A run's time limit counts from its start, and time its model calls wait for a slot moves the
// deadline, up to three times the limit (D84).
func TestRunDeadline(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	rr := e.Request(t)
	queued := rr.LatestRun
	if queued.TimeLimitSeconds != 15*60 {
		t.Fatalf("time limit = %d s, want QATimeout", queued.TimeLimitSeconds)
	}
	// It waited in the queue for 10 minutes; its limit still counts from the start.
	if _, err := e.Pool.Exec(ctx, "UPDATE runs SET created_at = now() - interval '10 minutes', deadline = now() + interval '5 minutes' WHERE id = $1", queued.ID); err != nil {
		t.Fatal(err)
	}
	run, _, err := e.Runs.Start(ctx, queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := run.Deadline.Sub(*run.StartedAt); got < 15*time.Minute-time.Second || got > 15*time.Minute+time.Second {
		t.Errorf("deadline %s after the start, want the 15 min limit", got)
	}
	if err := e.Runs.ExtendDeadline(ctx, run.ID, 4*time.Minute); err != nil {
		t.Fatal(err)
	}
	moved, _ := e.Runs.Run(ctx, run.ID)
	if got := moved.Deadline.Sub(run.Deadline); got < 4*time.Minute-time.Second || got > 4*time.Minute+time.Second {
		t.Errorf("deadline moved by %s, want the 4 minutes the call waited", got)
	}
	if err := e.Runs.ExtendDeadline(ctx, run.ID, 10*time.Hour); err != nil {
		t.Fatal(err)
	}
	capped, _ := e.Runs.Run(ctx, run.ID)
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
	web, err := e.Runs.AddRepo(ctx, e.User, runs.RepoInput{Name: "web/checkout-web", Remote: agentstest.GitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	e.Runs.WithReads(func(_ context.Context, repo uuid.UUID, role string) ([]runs.ReadRepo, error) {
		asked = append(asked, role)
		if repo != e.Repo.ID {
			return nil, nil
		}
		return []runs.ReadRepo{{ID: web.ID, Name: web.Name, Relation: "calls this repository"}}, nil
	})
	check := func(run runs.Run, want ...string) {
		t.Helper()
		if ok, _ := e.Runs.MayFetch(ctx, run, web.ID); !ok {
			t.Errorf("%s run may fetch its neighbour", run.Role)
		}
		run, _, err := e.Runs.Start(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.Runs.Briefing(ctx, run)
		if err != nil || len(b.Reads) != 1 || b.Reads[0].Name != web.Name || !strings.Contains(b.Prompt, "## Related repositories") ||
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
	rr := e.Request(t)
	check(*rr.LatestRun, "search their checkouts for where they use it", "check in their checkouts how they use it before you judge it")
	wi, err := e.Engineer.CreateWorkItem(ctx, e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	check(*wi.LatestRun, "your change must keep them working", "Change only demo: the other checkouts are for reading")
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
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{"compactor"}}}, &agentstest.Queue{}, slog.Default())
	repo, err := svc.Runs.AddRepo(ctx, u, runs.RepoInput{Name: "demo", Remote: agentstest.GitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Runs.RecordSync(ctx, repo.ID, strings.Repeat("a", 40), nil); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Audit.StartAudits(ctx, audit.AuditLimits{Refresh: time.Hour, Retry: runs.Retry{After: time.Hour, Times: 3}}); err != nil || n != 0 {
		t.Errorf("audits while only the Compactor may run: %d, %v", n, err)
	}
	if _, err := svc.Audit.AuditNow(ctx, u, repo.ID); err == nil || !strings.Contains(err.Error(), "Auditor runs are off") {
		t.Errorf("Audit now: %v", err)
	}
	if _, err := svc.Engineer.CreateWorkItem(ctx, u, engineer.WorkItemInput{RepoID: repo.ID, Title: "x", Start: true}); err == nil || !strings.Contains(err.Error(), "Engineer runs are off") {
		t.Errorf("an Engineer run: %v", err)
	}
	if _, err := svc.Compactor.QueueCompaction(ctx, u, repo.ID); err != nil {
		t.Errorf("the Compactor may run: %v", err)
	}
}
