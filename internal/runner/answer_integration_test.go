package runner

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/qa"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

// The whole way: a QA run whose agent wrote its review out as its answer. The runner calls the
// run's real submit tool with it, the review is stored, and the transcript shows the call and
// who made it (D115).
func TestWrittenOutReviewIsSubmitted(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, QA: qa.Config{Timeout: time.Hour}}, runstest.NoQueue{}, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, err := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "demo", Remote: dir})
	if err != nil {
		t.Fatal(err)
	}
	rr, err := svc.QA.CreateReviewRequest(ctx, lena, qa.ReviewRequestInput{RepoID: repo.ID, Title: "Greet by name", Base: "main", Head: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.QA.StartReview(ctx, rr.ID, lena.ID, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	rr, _ = svc.QA.ReviewRequest(ctx, rr.ID)
	run, token, err := svc.Runs.Start(ctx, rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	briefing, err := svc.Runs.Briefing(ctx, run)
	if err != nil || briefing.SubmitTool != "submit_review" {
		t.Fatalf("the briefing names the submit tool: %q, %v", briefing.SubmitTool, err)
	}
	mux := http.NewServeMux()
	mux.Handle("/run/mcp", mcpserver.RunHandler(svc, mem, nil, nil, "test", slog.Default()))
	mux.Handle("/run/v1/", svc.Runs.RunnerAPI())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r := &runner{env: Env{Token: token, URL: srv.URL}, http: &http.Client{Timeout: 5 * time.Second}, log: slog.Default()}
	b := Briefing{SubmitTool: briefing.SubmitTool, Reminder: briefing.Reminder}

	// The reminder's own example isn't a review.
	example := briefing.Reminder[strings.Index(briefing.Reminder, "{") : strings.LastIndex(briefing.Reminder, "}")+1]
	if ok, _ := r.submitAnswer(ctx, b, example); ok {
		t.Fatal("the reminder's example was submitted as the review")
	}
	answer := "```json\n" + `{"verdict": "approve", "summary": "Replaces hello() with greet(name); main calls it with world.", "comments": [{"path": "main.go", "line": "12", "severity": "minor", "body": "hello() is unused now."}]}` + "\n```"
	if ok, problem := r.submitAnswer(ctx, b, answer); !ok || problem != "" {
		t.Fatalf("the written-out review: submitted %v, problem %q", ok, problem)
	}
	rv, err := svc.QA.ReviewForRun(ctx, run.ID)
	if err != nil || rv == nil || rv.Verdict != "approve" || len(rv.Comments) != 1 || rv.Comments[0].Line != 12 {
		t.Fatalf("the stored review: %+v, %v", rv, err)
	}
	if st, err := r.state(); err != nil || !st.Submitted {
		t.Errorf("the run's state: %+v, %v", st, err)
	}
	events, _ := svc.Runs.Events(ctx, run.ID, 0, 100)
	var all []string
	for _, ev := range events {
		all = append(all, ev.Kind+" "+string(ev.Data))
	}
	transcript := strings.Join(all, "\n")
	for _, want := range []string{`"name": "submit_review"`, "wrote the arguments of submit_review as its answer instead of calling it", "isn't its result"} {
		if !strings.Contains(transcript, want) {
			t.Errorf("the transcript lacks %q:\n%s", want, transcript)
		}
	}
	// A second try finds the review submitted, as an agent calling twice would.
	if ok, problem := r.submitAnswer(ctx, b, answer); ok || !strings.Contains(problem, "already") {
		t.Errorf("submitting twice: %v, %q", ok, problem)
	}
}
