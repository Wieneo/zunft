package qa_test

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/enum"
	"zunft/internal/organizer"
	"zunft/internal/qa"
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
func startCase(t *testing.T, e *env) (agents.Set, qa.ReviewRequest) {
	t.Helper()
	svc := agents.New(e.Pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, ContextWindow: 32000}, QA: qa.Config{Timeout: 15 * time.Minute, MaxParts: 10, Parallel: 2, SplitTokenBudget: 10_000_000}}, e.Queue, slog.Default())
	rr, err := svc.QA.CreateReviewRequest(t.Context(), e.User, qa.ReviewRequestInput{RepoID: e.Repo.ID, Title: "Rework storage", Base: "main", Head: "main"})
	if err != nil {
		t.Fatal(err)
	}
	start := e.Queue.Starts[len(e.Queue.Starts)-1]
	plan := casePlan
	if err := svc.QA.StartReview(t.Context(), rr.ID, e.User.ID, start.Since, &plan); err != nil {
		t.Fatal(err)
	}
	// A retried start job does nothing.
	if err := svc.QA.StartReview(t.Context(), rr.ID, e.User.ID, start.Since, &plan); err != nil {
		t.Fatal(err)
	}
	rr, err = svc.QA.ReviewRequest(t.Context(), rr.ID)
	if err != nil {
		t.Fatal(err)
	}
	return svc, rr
}

// startCaseOCR is startCase with the OpenCodeReview pass on (D134).
func startCaseOCR(t *testing.T, e *env) (agents.Set, qa.ReviewRequest) {
	t.Helper()
	svc := agents.New(e.Pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, ContextWindow: 32000}, QA: qa.Config{Timeout: 15 * time.Minute, MaxParts: 10, Parallel: 2, SplitTokenBudget: 10_000_000, OpenCodeReview: true}}, e.Queue, slog.Default())
	rr, err := svc.QA.CreateReviewRequest(t.Context(), e.User, qa.ReviewRequestInput{RepoID: e.Repo.ID, Title: "Rework storage", Base: "main", Head: "main"})
	if err != nil {
		t.Fatal(err)
	}
	start := e.Queue.Starts[len(e.Queue.Starts)-1]
	plan := casePlan
	if err := svc.QA.StartReview(t.Context(), rr.ID, e.User.ID, start.Since, &plan); err != nil {
		t.Fatal(err)
	}
	rr, err = svc.QA.ReviewRequest(t.Context(), rr.ID)
	if err != nil {
		t.Fatal(err)
	}
	return svc, rr
}

// ocr finds the OpenCodeReview pass's part in a case.
func ocr(c *qa.Split) qa.Part {
	for _, t := range c.Parts {
		if t.Kind == enum.PartKindOCR {
			return t
		}
	}
	return qa.Part{}
}

func statuses(c *qa.Split) string {
	var s []string
	for _, t := range c.Parts {
		s = append(s, string(t.Status))
	}
	return strings.Join(s, " ")
}

// finish plays a task's run: it submits the review (or doesn't) and ends.
func finish(t *testing.T, svc agents.Set, task qa.Part, review *qa.ReviewInput) {
	t.Helper()
	run, _, err := svc.Runs.Start(t.Context(), *task.RunID)
	if err != nil {
		t.Fatal(err)
	}
	status := enum.RunFailed
	if review != nil {
		if _, err := svc.QA.SubmitReview(t.Context(), run, *review); err != nil {
			t.Fatal(err)
		}
		status = enum.RunSucceeded
	}
	if _, err := svc.Runs.Finish(t.Context(), run.ID, status, "The agent ended without submitting its result."); err != nil {
		t.Fatal(err)
	}
	c, _ := svc.QA.SplitOfPart(t.Context(), task.ID)
	if err := svc.QA.AdvanceSplit(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}

func current(t *testing.T, svc agents.Set, id qa.ReviewRequest) *qa.Split {
	t.Helper()
	rr, err := svc.QA.ReviewRequest(t.Context(), id.ID)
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
	if rr.LatestRun != nil || c == nil || len(c.Parts) != 4 || c.Status != enum.SplitRunning {
		t.Fatalf("a large review is a case of 3 parts and a synthesis: %+v", rr)
	}
	if statuses(c) != "running running pending pending" {
		t.Fatalf("two parts at a time: %s", statuses(c))
	}

	// A part's briefing: its files, the overview, what's skipped.
	run, err := svc.Runs.Run(ctx, *c.Parts[0].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "part 1, api") || !strings.Contains(b.Prompt, "- api/a.go (+300 −0)") ||
		!strings.Contains(b.Prompt, "Part 3, db:") || !strings.Contains(b.Prompt, "go.sum") {
		t.Fatalf("part briefing: %v\n%s", err, b.Prompt)
	}

	// Part 1 submits; part 3 starts.
	finish(t, svc, c.Parts[0], &qa.ReviewInput{Verdict: "comment", Summary: "api: New Store interface, used by core.", Comments: []qa.Comment{
		{Path: "api/a.go", Line: 12, Severity: "minor", Body: "Name the error."},
	}})
	c = current(t, svc, rr)
	if statuses(c) != "done running running pending" || !strings.Contains(c.Summary, "Part 1 (api): api: New Store interface") {
		t.Fatalf("after part 1: %s, summary %q", statuses(c), c.Summary)
	}
	// The part's review is in its task, not the request's review.
	if rr2, _ := svc.QA.ReviewRequest(ctx, rr.ID); rr2.Review != nil || c.Parts[0].Result == nil || c.Parts[0].Result.Comments[0].Body != "Name the error." {
		t.Fatalf("part result: %+v, review %+v", c.Parts[0].Result, rr2.Review)
	}

	// Part 2 fails twice: not covered.
	finish(t, svc, c.Parts[1], nil)
	c = current(t, svc, rr)
	if c.Parts[1].Status != enum.PartRunning || c.Parts[1].Attempts != 2 {
		t.Fatalf("a failed part is tried again: %+v", c.Parts[1])
	}
	finish(t, svc, c.Parts[1], nil)
	c = current(t, svc, rr)
	if c.Parts[1].Status != enum.PartFailed {
		t.Fatalf("part 2 after two failures: %+v", c.Parts[1])
	}

	// Part 3 submits; the synthesis starts, briefed with the results.
	finish(t, svc, c.Parts[2], &qa.ReviewInput{Verdict: "request_changes", Summary: "db: Store implemented.", Comments: []qa.Comment{
		{Path: "db/d.go", Line: 3, Severity: "blocker", Body: "The transaction is never committed."},
	}})
	c = current(t, svc, rr)
	if statuses(c) != "done failed done running" {
		t.Fatalf("synthesis: %s", statuses(c))
	}
	run, _ = svc.Runs.Run(ctx, *c.Parts[3].RunID)
	b, err = svc.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "- db/d.go:3 [blocker] The transaction is never committed.") ||
		!strings.Contains(b.Prompt, "Not reviewed, because their part's run failed twice: core/c.go") {
		t.Fatalf("synthesis briefing: %v\n%s", err, b.Prompt)
	}

	finish(t, svc, c.Parts[3], &qa.ReviewInput{Verdict: "request_changes", Summary: "Store moves to db; core wasn't reviewed.", Comments: []qa.Comment{
		{Path: "db/d.go", Line: 3, Severity: "blocker", Body: "The transaction is never committed."},
	}})
	got, _ := svc.QA.ReviewRequest(ctx, rr.ID)
	if got.Split.Status != enum.SplitDone || got.Review == nil || got.Review.SplitID == nil || !slices.Equal(got.Review.Uncovered, []string{"core/c.go"}) {
		t.Fatalf("done: case %s, review %+v", got.Split.Status, got.Review)
	}
	if _, err := svc.QA.ReviewAgain(ctx, e.User, rr.ID); err != nil {
		t.Errorf("once the case ended, the change can be reviewed again: %v", err)
	}
}

// Without a synthesis, plain code merges the parts' reviews; nothing they found is lost.
func TestReviewInPartsMerge(t *testing.T) {
	e := setup(t, 1000)
	svc, rr := startCase(t, e)
	c := rr.Split
	finish(t, svc, c.Parts[0], &qa.ReviewInput{Verdict: "comment", Summary: "api ok.", Comments: []qa.Comment{
		{Path: "api/a.go", Line: 1, Severity: "nit", Body: "Typo."},
	}})
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[1], &qa.ReviewInput{Verdict: "request_changes", Summary: "core broken.", Comments: []qa.Comment{
		{Path: "core/c.go", Line: 9, Severity: "blocker", Body: "Deadlock."},
	}})
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[2], &qa.ReviewInput{Verdict: "approve", Summary: "db ok."})
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[3], nil)
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[3], nil)

	got, _ := svc.QA.ReviewRequest(t.Context(), rr.ID)
	r := got.Review
	if got.Split.Status != enum.SplitDone || r == nil || r.RunID != nil || r.Verdict != "request_changes" || len(r.Comments) != 2 ||
		r.Comments[0].Body != "Deadlock." || !strings.Contains(r.Summary, "didn't run") || !strings.Contains(r.Summary, "Part 2 of 3 (core): core broken.") {
		t.Fatalf("merged: case %s, review %+v", got.Split.Status, r)
	}

	// Cancelling an ended case is refused; a running one stops with its runs.
	if err := svc.QA.CancelSplit(t.Context(), e.User, got.Split.ID); err == nil {
		t.Error("an ended case can't be cancelled")
	}
	_, rr2 := startCase(t, e)
	if err := svc.QA.CancelSplit(t.Context(), e.User, rr2.Split.ID); err != nil {
		t.Fatal(err)
	}
	c = current(t, svc, rr2)
	if c.Status != enum.SplitCancelled {
		t.Fatalf("cancelled: %s", c.Status)
	}
	for _, task := range c.Parts {
		if task.RunID != nil && task.RunStatus != enum.RunCancelled {
			t.Errorf("task %s's run is %s", task.Title, task.RunStatus)
		}
	}
	if _, err := svc.QA.ReviewAgain(t.Context(), e.User, rr2.ID); err != nil {
		t.Errorf("after cancelling, the change can be reviewed again: %v", err)
	}
}

// With the OpenCodeReview pass on, a review is a case whose OpenCodeReview pass runs in
// parallel with the parts and never reaches them; the synthesis merges the pass's findings
// into the one review, and the pass's verdict doesn't count.
func TestReviewWithOpenCodeReview(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	svc, rr := startCaseOCR(t, e)
	c := rr.Split
	if c == nil || len(c.Parts) != 5 || c.Status != enum.SplitRunning {
		t.Fatalf("with the OCR pass, a review is 3 parts, the pass and a synthesis: %+v", rr)
	}
	if statuses(c) != "running running pending pending pending" {
		t.Fatalf("two parts at a time: %s", statuses(c))
	}
	oc := ocr(c)
	if oc.Kind != enum.PartKindOCR {
		t.Fatalf("no OpenCodeReview pass part: %+v", c.Parts)
	}

	// The OCR pass's briefing never shows the parts' findings, and the parts' briefings never
	// show the pass's: each reviews on its own.
	finish(t, svc, c.Parts[0], &qa.ReviewInput{Verdict: "comment", Summary: "api ok.", Comments: []qa.Comment{
		{Path: "api/a.go", Line: 1, Severity: "nit", Body: "Typo."},
	}})
	c = current(t, svc, rr)
	if statuses(c) != "done running running pending pending" {
		t.Fatalf("after part 1: %s", statuses(c))
	}
	finish(t, svc, c.Parts[1], &qa.ReviewInput{Verdict: "comment", Summary: "core ok."})
	c = current(t, svc, rr)
	if statuses(c) != "done done running running pending" {
		t.Fatalf("the pass starts when a slot frees: %s", statuses(c))
	}
	run, err := svc.Runs.Run(ctx, *c.Parts[3].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "OpenCodeReview") || !strings.Contains(b.Prompt, "ocr review") ||
		strings.Contains(b.Prompt, "api ok.") || strings.Contains(b.Prompt, "core ok.") {
		t.Fatalf("OCR briefing: %v\n%s", err, b.Prompt)
	}
	run, err = svc.Runs.Run(ctx, *c.Parts[2].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err = svc.Runs.Briefing(ctx, run)
	if err != nil || strings.Contains(b.Prompt, "OpenCodeReview") {
		t.Fatalf("a QA part must not see the pass: %v\n%s", err, b.Prompt)
	}

	// The pass reports findings as a part would; the synthesis sees them, labelled.
	finish(t, svc, c.Parts[3], &qa.ReviewInput{Verdict: "comment", Summary: "OCR found a likely NPE.", Comments: []qa.Comment{
		{Path: "api/a.go", Line: 5, Severity: "blocker", Body: "Dereference before the nil check."},
	}})
	finish(t, svc, c.Parts[2], &qa.ReviewInput{Verdict: "request_changes", Summary: "db broken.", Comments: []qa.Comment{
		{Path: "db/d.go", Line: 3, Severity: "blocker", Body: "The transaction is never committed."},
	}})
	c = current(t, svc, rr)
	if statuses(c) != "done done done done running" {
		t.Fatalf("synthesis: %s", statuses(c))
	}
	run, err = svc.Runs.Run(ctx, *c.Parts[4].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err = svc.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "The OpenCodeReview pass: comment") ||
		!strings.Contains(b.Prompt, "- api/a.go:5 [blocker] Dereference before the nil check.") ||
		!strings.Contains(b.Prompt, "- db/d.go:3 [blocker] The transaction is never committed.") {
		t.Fatalf("synthesis briefing without the pass's findings: %v\n%s", err, b.Prompt)
	}

	finish(t, svc, c.Parts[4], &qa.ReviewInput{Verdict: "request_changes", Summary: "Returns too early; OCR's blocker stands.", Comments: []qa.Comment{
		{Path: "api/a.go", Line: 5, Severity: "blocker", Body: "Dereference before the nil check."},
		{Path: "db/d.go", Line: 3, Severity: "blocker", Body: "The transaction is never committed."},
	}})
	got, err := svc.QA.ReviewRequest(ctx, rr.ID)
	if err != nil || got.Review == nil || len(got.Review.Comments) != 2 {
		t.Fatalf("review: %+v, %v", got, err)
	}
	if len(got.Review.Uncovered) != 0 {
		t.Fatalf("nothing should be uncovered: %+v", got.Review.Uncovered)
	}
}

// The pass's verdict never decides the review, and the merge without a synthesis keeps its
// comments while the parts' verdicts alone set the review's.
func TestReviewWithOpenCodeReviewMerge(t *testing.T) {
	e := setup(t, 1000)
	svc, rr := startCaseOCR(t, e)
	c := rr.Split
	finish(t, svc, c.Parts[0], &qa.ReviewInput{Verdict: "approve", Summary: "api ok."})
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[1], &qa.ReviewInput{Verdict: "approve", Summary: "core ok."})
	c = current(t, svc, rr)
	// The pass and part 3 run; both submit, then the synthesis fails twice and plain code merges.
	finish(t, svc, c.Parts[2], &qa.ReviewInput{Verdict: "approve", Summary: "db ok."})
	c = current(t, svc, rr)
	// The pass asks for changes; its verdict must not lower the parts' "approve".
	finish(t, svc, c.Parts[3], &qa.ReviewInput{Verdict: "request_changes", Summary: "OCR: a nit in api.", Comments: []qa.Comment{
		{Path: "api/a.go", Line: 9, Severity: "nit", Body: "Name the constant."},
	}})
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[4], nil)
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[4], nil)

	got, _ := svc.QA.ReviewRequest(t.Context(), rr.ID)
	r := got.Review
	if got.Split.Status != enum.SplitDone || r == nil || r.RunID != nil {
		t.Fatalf("merged: case %s, review %+v", got.Split.Status, r)
	}
	// The pass's "request_changes" didn't set the review's verdict: it stands at comment because
	// its one comment came in, nothing more.
	if r.Verdict != "comment" {
		t.Fatalf("the pass's verdict counted: %s", r.Verdict)
	}
	// ...and its comment is merged in, named.
	if len(r.Comments) != 1 || r.Comments[0].Body != "Name the constant." || !strings.Contains(r.Summary, "OpenCodeReview pass: OCR: a nit in api.") {
		t.Fatalf("OCR comment not merged: %+v\n%s", r.Comments, r.Summary)
	}
}

// A failed OpenCodeReview pass doesn't mark the change uncovered: QA's parts still covered it.
func TestReviewOpenCodeReviewFailure(t *testing.T) {
	e := setup(t, 1000)
	svc, rr := startCaseOCR(t, e)
	c := rr.Split
	for _, tc := range []struct {
		i        int
		review   *qa.ReviewInput
		failEach bool
	}{{i: 0, review: &qa.ReviewInput{Verdict: "approve", Summary: "api ok."}},
		{i: 1, review: &qa.ReviewInput{Verdict: "approve", Summary: "core ok."}}} {
		finish(t, svc, c.Parts[tc.i], tc.review)
		c = current(t, svc, rr)
	}
	oc := ocr(c)
	finish(t, svc, oc, nil)
	c = current(t, svc, rr)
	finish(t, svc, ocr(c), nil)
	c = current(t, svc, rr)
	finish(t, svc, c.Parts[2], &qa.ReviewInput{Verdict: "approve", Summary: "db ok."})
	c = current(t, svc, rr)
	run, err := svc.Runs.Run(t.Context(), *c.Parts[4].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Runs.Briefing(t.Context(), run)
	if err != nil || !strings.Contains(b.Prompt, "The OpenCodeReview pass: not reviewed") {
		t.Fatalf("synthesis isn't told the pass failed: %v\n%s", err, b.Prompt)
	}
	finish(t, svc, c.Parts[4], &qa.ReviewInput{Verdict: "approve", Summary: "All reviewed."})
	got, _ := svc.QA.ReviewRequest(t.Context(), rr.ID)
	if got.Review == nil || len(got.Review.Uncovered) != 0 {
		t.Fatalf("QA covered the change; the failed pass must not mark it uncovered: %+v", got.Review)
	}
}
