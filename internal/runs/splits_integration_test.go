package runs_test

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/organizer"
	"zunft/internal/runs"
)

// casePlan: three parts of a large change.
var casePlan = organizer.Plan{
	Files: []organizer.ChangedFile{
		{Path: "api/a.go", Added: 300}, {Path: "core/c.go", Added: 200}, {Path: "db/d.go", Added: 100},
	},
	Skipped: []string{"go.sum"},
	Tokens:  90000,
	Parts: []organizer.PlanPart{
		{Title: "api", Files: []string{"api/a.go"}, Tokens: 40000},
		{Title: "core", Files: []string{"core/c.go"}, Tokens: 30000},
		{Title: "db", Files: []string{"db/d.go"}, Tokens: 20000},
	},
}

// startCase creates a review request and starts it with casePlan, two parts at a time.
func startCase(t *testing.T, e *env) (agents.Set, runs.ReviewRequest) {
	t.Helper()
	svc := agents.New(e.pool, runs.Config{
		Backend: "process", Harness: "crush", TokenBudget: 1000, QATimeout: 15 * time.Minute,
		AllowLocalRepos: true, ContextWindow: 32000, ReviewParallel: 2,
	}, e.queue, slog.Default())
	rr, err := svc.Runs.CreateReviewRequest(t.Context(), e.user, runs.ReviewRequestInput{RepoID: e.repo.ID, Title: "Rework storage", Base: "main", Head: "main"})
	if err != nil {
		t.Fatal(err)
	}
	start := e.queue.starts[len(e.queue.starts)-1]
	plan := casePlan
	if err := svc.Runs.StartReview(t.Context(), rr.ID, e.user.ID, start.since, &plan); err != nil {
		t.Fatal(err)
	}
	// A retried start job does nothing.
	if err := svc.Runs.StartReview(t.Context(), rr.ID, e.user.ID, start.since, &plan); err != nil {
		t.Fatal(err)
	}
	rr, err = svc.Runs.ReviewRequest(t.Context(), rr.ID)
	if err != nil {
		t.Fatal(err)
	}
	return svc, rr
}

func statuses(c *runs.Split) string {
	var s []string
	for _, t := range c.Tasks {
		s = append(s, t.Status)
	}
	return strings.Join(s, " ")
}

// finish plays a task's run: it submits the review (or doesn't) and ends.
func finish(t *testing.T, svc agents.Set, task runs.Part, review *runs.ReviewInput) {
	t.Helper()
	run, _, err := svc.Runs.Start(t.Context(), *task.RunID)
	if err != nil {
		t.Fatal(err)
	}
	status := "failed"
	if review != nil {
		if _, err := svc.Runs.SubmitReview(t.Context(), run, *review); err != nil {
			t.Fatal(err)
		}
		status = "succeeded"
	}
	if _, err := svc.Runs.Finish(t.Context(), run.ID, status, "The agent ended without submitting its result."); err != nil {
		t.Fatal(err)
	}
	c, _ := svc.Runs.SplitOfPart(t.Context(), task.ID)
	if err := svc.Runs.AdvanceSplit(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}

func current(t *testing.T, svc agents.Set, id runs.ReviewRequest) *runs.Split {
	t.Helper()
	rr, err := svc.Runs.ReviewRequest(t.Context(), id.ID)
	if err != nil || rr.Split == nil {
		t.Fatalf("review request: %+v, %v", rr, err)
	}
	return rr.Split
}

func TestReviewInParts(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	svc, rr := startCase(t, e)
	c := rr.Split
	if rr.LatestRun != nil || c == nil || len(c.Tasks) != 4 || c.Status != "running" {
		t.Fatalf("a large review is a case of 3 parts and a synthesis: %+v", rr)
	}
	if statuses(c) != "running running pending pending" {
		t.Fatalf("two parts at a time: %s", statuses(c))
	}

	// A part's briefing: its files, the overview, what's skipped.
	run, err := svc.Runs.Run(ctx, *c.Tasks[0].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "part 1, api") || !strings.Contains(b.Prompt, "- api/a.go (+300 −0)") ||
		!strings.Contains(b.Prompt, "Part 3, db:") || !strings.Contains(b.Prompt, "go.sum") {
		t.Fatalf("part briefing: %v\n%s", err, b.Prompt)
	}

	// Part 1 submits; part 3 starts.
	finish(t, svc, c.Tasks[0], &runs.ReviewInput{Verdict: "comment", Summary: "api: New Store interface, used by core.", Comments: []runs.Comment{
		{Path: "api/a.go", Line: 12, Severity: "minor", Body: "Name the error."},
	}})
	c = current(t, svc, rr)
	if statuses(c) != "done running running pending" || !strings.Contains(c.Summary, "Part 1 (api): api: New Store interface") {
		t.Fatalf("after part 1: %s, summary %q", statuses(c), c.Summary)
	}
	// The part's review is in its task, not the request's review.
	if rr2, _ := svc.Runs.ReviewRequest(ctx, rr.ID); rr2.Review != nil || c.Tasks[0].Result == nil || c.Tasks[0].Result.Comments[0].Body != "Name the error." {
		t.Fatalf("part result: %+v, review %+v", c.Tasks[0].Result, rr2.Review)
	}

	// Part 2 fails twice: not covered.
	finish(t, svc, c.Tasks[1], nil)
	c = current(t, svc, rr)
	if c.Tasks[1].Status != "running" || c.Tasks[1].Attempts != 2 {
		t.Fatalf("a failed part is tried again: %+v", c.Tasks[1])
	}
	finish(t, svc, c.Tasks[1], nil)
	c = current(t, svc, rr)
	if c.Tasks[1].Status != "failed" {
		t.Fatalf("part 2 after two failures: %+v", c.Tasks[1])
	}

	// Part 3 submits; the synthesis starts, briefed with the results.
	finish(t, svc, c.Tasks[2], &runs.ReviewInput{Verdict: "request_changes", Summary: "db: Store implemented.", Comments: []runs.Comment{
		{Path: "db/d.go", Line: 3, Severity: "blocker", Body: "The transaction is never committed."},
	}})
	c = current(t, svc, rr)
	if statuses(c) != "done failed done running" {
		t.Fatalf("synthesis: %s", statuses(c))
	}
	run, _ = svc.Runs.Run(ctx, *c.Tasks[3].RunID)
	b, err = svc.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "- db/d.go:3 [blocker] The transaction is never committed.") ||
		!strings.Contains(b.Prompt, "Not reviewed, because their part's run failed twice: core/c.go") {
		t.Fatalf("synthesis briefing: %v\n%s", err, b.Prompt)
	}

	finish(t, svc, c.Tasks[3], &runs.ReviewInput{Verdict: "request_changes", Summary: "Store moves to db; core wasn't reviewed.", Comments: []runs.Comment{
		{Path: "db/d.go", Line: 3, Severity: "blocker", Body: "The transaction is never committed."},
	}})
	got, _ := svc.Runs.ReviewRequest(ctx, rr.ID)
	if got.Split.Status != "done" || got.Review == nil || got.Review.SplitID == nil || !slices.Equal(got.Review.Uncovered, []string{"core/c.go"}) {
		t.Fatalf("done: case %s, review %+v", got.Split.Status, got.Review)
	}
	if _, err := svc.Runs.ReviewAgain(ctx, e.user, rr.ID); err != nil {
		t.Errorf("once the case ended, the change can be reviewed again: %v", err)
	}
}

// Without a synthesis, plain code merges the parts' reviews; nothing they found is lost.
func TestReviewInPartsMerge(t *testing.T) {
	e := setup(t, 1000)
	svc, rr := startCase(t, e)
	c := rr.Split
	finish(t, svc, c.Tasks[0], &runs.ReviewInput{Verdict: "comment", Summary: "api ok.", Comments: []runs.Comment{
		{Path: "api/a.go", Line: 1, Severity: "nit", Body: "Typo."},
	}})
	c = current(t, svc, rr)
	finish(t, svc, c.Tasks[1], &runs.ReviewInput{Verdict: "request_changes", Summary: "core broken.", Comments: []runs.Comment{
		{Path: "core/c.go", Line: 9, Severity: "blocker", Body: "Deadlock."},
	}})
	c = current(t, svc, rr)
	finish(t, svc, c.Tasks[2], &runs.ReviewInput{Verdict: "approve", Summary: "db ok."})
	c = current(t, svc, rr)
	finish(t, svc, c.Tasks[3], nil)
	c = current(t, svc, rr)
	finish(t, svc, c.Tasks[3], nil)

	got, _ := svc.Runs.ReviewRequest(t.Context(), rr.ID)
	r := got.Review
	if got.Split.Status != "done" || r == nil || r.RunID != nil || r.Verdict != "request_changes" || len(r.Comments) != 2 ||
		r.Comments[0].Body != "Deadlock." || !strings.Contains(r.Summary, "didn't run") || !strings.Contains(r.Summary, "Part 2 of 3 (core): core broken.") {
		t.Fatalf("merged: case %s, review %+v", got.Split.Status, r)
	}

	// Cancelling an ended case is refused; a running one stops with its runs.
	if err := svc.Runs.CancelSplit(t.Context(), e.user, got.Split.ID); err == nil {
		t.Error("an ended case can't be cancelled")
	}
	_, rr2 := startCase(t, e)
	if err := svc.Runs.CancelSplit(t.Context(), e.user, rr2.Split.ID); err != nil {
		t.Fatal(err)
	}
	c = current(t, svc, rr2)
	if c.Status != "cancelled" {
		t.Fatalf("cancelled: %s", c.Status)
	}
	for _, task := range c.Tasks {
		if task.RunID != nil && task.RunStatus != "cancelled" {
			t.Errorf("task %s's run is %s", task.Title, task.RunStatus)
		}
	}
	if _, err := svc.Runs.ReviewAgain(t.Context(), e.user, rr2.ID); err != nil {
		t.Errorf("after cancelling, the change can be reviewed again: %v", err)
	}
}
