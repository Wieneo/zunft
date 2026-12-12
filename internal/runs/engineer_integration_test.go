package runs_test

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/findings"
	"zunft/internal/runs"
)

func TestEngineerRun(t *testing.T) {
	e := setup(t, 1000)
	wi, err := e.svc.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{
		RepoID: e.repo.ID, Title: "Add Median to stats!", Description: "Median of a slice.", Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if wi.Base != "main" || wi.LatestRun == nil || wi.LatestRun.Role != "engineer" || len(e.queue.ids) != 1 {
		t.Fatalf("ticket = %+v, queued %v: want base main and a queued Engineer run", wi, e.queue.ids)
	}
	if _, err := e.svc.Runs.StartEngineer(t.Context(), e.user, wi.ID); err == nil {
		t.Error("a second run while one is queued must be refused")
	}

	run, _, err := e.svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.Runs.Briefing(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	branch := "zunft/" + wi.ID.String()[:8] + "-add-median-to-stats"
	if b.Branch != branch || b.ReadOnly || b.GitAuthorName != "Zunft" || b.Title != wi.Title {
		t.Errorf("briefing = %+v", b)
	}
	// Zunft's tools are named as Crush shows them.
	for _, want := range []string{"Add Median to stats!", "Median of a slice.", branch, "`mcp__zunft__submit_result`", "`mcp__zunft__search_memory`"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if !strings.Contains(b.Reminder, "mcp__zunft__submit_result tool") {
		t.Errorf("reminder = %q", b.Reminder)
	}

	// A QA run can't submit a result, and the input is checked.
	if _, err := e.svc.Runs.SubmitResult(t.Context(), runs.Run{Role: "qa"}, runs.ResultInput{Summary: "x"}); err == nil {
		t.Error("a QA run must not submit a result")
	}
	if _, err := e.svc.Runs.SubmitResult(t.Context(), run, runs.ResultInput{}); err == nil {
		t.Error("an empty summary must be refused")
	}
	cs, err := e.svc.Runs.SubmitResult(t.Context(), run, runs.ResultInput{Summary: "Added Median with tests."})
	if err != nil || cs.Status != "pending" {
		t.Fatalf("SubmitResult = %+v, %v", cs, err)
	}
	if _, err := e.svc.Runs.SubmitResult(t.Context(), run, runs.ResultInput{Summary: "again"}); !errors.Is(err, runs.ErrAlreadySubmitted) {
		t.Errorf("second submit: %v", err)
	}

	sha := strings.Repeat("a", 40)
	var invalid *core.ValidationError
	if _, err := e.svc.Runs.UploadChangeSet(t.Context(), run, runs.Upload{Branch: "zunft/other", BaseSHA: sha, HeadSHA: sha, Bundle: []byte("x")}); !errors.As(err, &invalid) {
		t.Errorf("another branch: %v, want a validation error", err)
	}
	if _, err := e.svc.Runs.UploadChangeSet(t.Context(), run, runs.Upload{Branch: branch, BaseSHA: sha, HeadSHA: sha, Bundle: make([]byte, 2<<20)}); !errors.As(err, &invalid) {
		t.Errorf("too large: %v, want a validation error", err)
	}
	cs, err = e.svc.Runs.UploadChangeSet(t.Context(), run, runs.Upload{
		Branch: branch, BaseSHA: sha, HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle"),
	})
	if err != nil || cs.Status != "checking" || cs.BundleSize != 6 || len(e.queue.checks) != 1 || e.queue.checks[0] != cs.ID {
		t.Fatalf("upload = %+v, %v; checks queued %v", cs, err, e.queue.checks)
	}
	if _, err := e.svc.Runs.UploadChangeSet(t.Context(), run, runs.Upload{Branch: branch}); !errors.Is(err, runs.ErrNothingToUpload) {
		t.Errorf("second upload: %v", err)
	}
	if b, err := e.svc.Runs.Bundle(t.Context(), cs.ID); err != nil || string(b) != "bundle" {
		t.Errorf("Bundle = %q, %v", b, err)
	}

	cs, err = e.svc.Runs.FinishCheck(t.Context(), cs.ID, []runs.Check{{Name: "One zunft/ branch", OK: true}, {Name: "No secrets", OK: false, Detail: "gitleaks found github-pat in x.go."}},
		[]runs.File{{Path: "stats/median.go", Added: 12}}, "diff --git a/x b/x\n")
	if err != nil || cs.Status != "rejected" {
		t.Fatalf("FinishCheck = %+v, %v", cs, err)
	}
	full, err := e.svc.Runs.ChangeSet(t.Context(), cs.ID)
	if err != nil || full.Diff == "" || len(full.Files) != 1 || len(full.Checks) != 2 {
		t.Errorf("ChangeSet = %+v, %v", full, err)
	}
	got, err := e.svc.Runs.WorkItem(t.Context(), wi.ID)
	if err != nil || got.ChangeSet == nil || got.ChangeSet.ID != cs.ID || got.ChangeSet.Diff != "" {
		t.Errorf("ticket's change set = %+v, %v (no diff in lists)", got.ChangeSet, err)
	}
	events, _ := e.svc.Runs.Events(t.Context(), run.ID, 0, 100)
	if n := len(events); n == 0 || !strings.Contains(string(events[n-1].Data), "Change set rejected") {
		t.Errorf("the transcript should end with the rejection: %v", events)
	}
}

func TestEngineerQuestionAndMissingUpload(t *testing.T) {
	e := setup(t, 1000)
	wi, err := e.svc.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Make it faster", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	cs, err := e.svc.Runs.SubmitResult(t.Context(), run, runs.ResultInput{Summary: "Looked at the hot paths.", Question: "Which endpoint is slow?"})
	if err != nil || cs.Status != "question" || cs.Question != "Which endpoint is slow?" {
		t.Fatalf("question = %+v, %v", cs, err)
	}
	// A question's commits are uploaded once, for the run that continues after an answer (D100);
	// it stays a question.
	if cs, err := e.svc.Runs.UploadChangeSet(t.Context(), run, runs.Upload{Branch: "x"}); err != nil || cs.Status != "question" {
		t.Errorf("a question's upload: %+v, %v", cs, err)
	}
	if _, err := e.svc.Runs.UploadChangeSet(t.Context(), run, runs.Upload{Branch: "x"}); !errors.Is(err, runs.ErrNothingToUpload) {
		t.Errorf("a question takes one upload: %v", err)
	}
	if missing, _ := e.svc.Runs.MarkChangeSetMissing(t.Context(), run.ID); missing {
		t.Error("a question isn't a missing upload")
	}
	if _, err := e.svc.Runs.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}

	// The next run submits but never uploads.
	run2, err := e.svc.Runs.StartEngineer(t.Context(), e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	run2, _, _ = e.svc.Runs.Start(t.Context(), run2.ID)
	if _, err := e.svc.Runs.SubmitResult(t.Context(), run2, runs.ResultInput{Summary: "Done."}); err != nil {
		t.Fatal(err)
	}
	if missing, err := e.svc.Runs.MarkChangeSetMissing(t.Context(), run2.ID); !missing || err != nil {
		t.Errorf("MarkChangeSetMissing = %v, %v", missing, err)
	}
	if cs, _ := e.svc.Runs.ChangeSetForRun(t.Context(), run2.ID); cs == nil || cs.Status != "missing" {
		t.Errorf("change set = %+v, want missing", cs)
	}
}

func TestBranchName(t *testing.T) {
	e := setup(t, 1000)
	wi, err := e.svc.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "   Fix: the parser crashes on ÄÖÜ input, and on very long lines that exceed the buffer  "})
	if err != nil {
		t.Fatal(err)
	}
	got := runs.BranchName(wi.ID, wi.Title)
	want := "zunft/" + wi.ID.String()[:8] + "-fix-the-parser-crashes-on-input-and-on-v"
	if got != want {
		t.Errorf("BranchName = %q, want %q", got, want)
	}
}

// A task made from a finding acknowledges it, so it leaves the Inbox; one decided already stays
// as it is.
func TestTaskFromFinding(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	store := findings.New(e.pool)
	if _, _, err := store.Report(ctx, []string{"auditor:operations"}, &e.repo.ID, []findings.Result{
		{Detector: "auditor:operations", Fingerprint: "a", Domain: "code", Severity: "medium", Title: "No readiness probe", Explanation: "x"},
		{Detector: "auditor:operations", Fingerprint: "b", Domain: "code", Severity: "medium", Title: "No resource limits", Explanation: "x"},
	}); err != nil {
		t.Fatal(err)
	}
	open, _ := store.OpenInRepo(ctx, e.repo.ID)
	probe, limits := open[0], open[1]
	if _, err := store.Decide(ctx, e.user, limits.ID, "dismissed", "Set in the chart."); err != nil {
		t.Fatal(err)
	}
	for _, f := range []findings.Finding{probe, limits} {
		if _, err := e.svc.Runs.CreateWorkItem(ctx, e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: f.Title, Finding: &f.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if f, _ := store.Get(ctx, probe.ID); f.Status != "acknowledged" {
		t.Errorf("the finding a task is made from: %s", f.Status)
	}
	if f, _ := store.Get(ctx, limits.ID); f.Status != "dismissed" {
		t.Errorf("a dismissed finding: %s", f.Status)
	}
}

func TestWebAddresses(t *testing.T) {
	e := setup(t, 1000)
	wi, err := e.svc.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{
		RepoID: e.repo.ID, Title: "Follow the guide", Description: "See https://docs.example.com/guide. And (https://kubernetes.io/docs/x).", Start: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if _, err := e.svc.Runs.Briefing(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"https://docs.example.com/guide", "https://kubernetes.io/docs/x"} {
		if src, ok, _ := e.svc.Runs.WebURLSource(t.Context(), run.ID, u); !ok || src != "briefing" {
			t.Errorf("%s: %q, %v; want from the briefing", u, src, ok)
		}
	}
	// The runner reports the repository's addresses once, before the first model call.
	if err := e.svc.Runs.ReportRepoURLs(t.Context(), run, []string{"https://gardener.cloud/docs/", "http://plain.example/"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := e.svc.Runs.WebURLSource(t.Context(), run.ID, "http://plain.example/"); ok {
		t.Error("only https addresses are kept")
	}
	if err := e.svc.Runs.ReportRepoURLs(t.Context(), run, []string{"https://attacker.example/x"}); !errors.Is(err, runs.ErrTooLate) {
		t.Errorf("a second report: %v", err)
	}
	if err := e.svc.Runs.Charge(t.Context(), run.ID, 10); err != nil {
		t.Fatal(err)
	}
	run, _ = e.svc.Runs.Run(t.Context(), run.ID)
	wi2, _ := e.svc.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "x", Start: true})
	run2, _, _ := e.svc.Runs.Start(t.Context(), wi2.LatestRun.ID)
	_ = e.svc.Runs.Charge(t.Context(), run2.ID, 10)
	run2, _ = e.svc.Runs.Run(t.Context(), run2.ID)
	if err := e.svc.Runs.ReportRepoURLs(t.Context(), run2, []string{"https://attacker.example/x"}); !errors.Is(err, runs.ErrTooLate) {
		t.Errorf("a report after the agent started: %v", err)
	}

	for i := 1; i <= 2; i++ {
		if n, err := e.svc.Runs.TakeWebRequest(t.Context(), run.ID, 2); err != nil || n != i {
			t.Errorf("request %d: %d, %v", i, n, err)
		}
	}
	if _, err := e.svc.Runs.TakeWebRequest(t.Context(), run.ID, 2); !errors.Is(err, runs.ErrWebBudget) {
		t.Errorf("over budget: %v", err)
	}
}

func TestURLsIn(t *testing.T) {
	got := runs.URLsIn("Docs: https://a.example/x, and https://b.example/y?z=1. Also <https://c.example/> and http://d.example/.")
	if strings.Join(got, " ") != "https://a.example/x https://b.example/y?z=1 https://c.example/" {
		t.Errorf("URLsIn = %v", got)
	}
}

func TestRunsOff(t *testing.T) {
	e := setup(t, 1000)
	off := agents.New(e.pool, runs.Config{Backend: "none", EngineerTimeout: time.Hour, QATimeout: time.Hour, AllowLocalRepos: true}, e.queue, slog.Default())
	if _, err := off.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "x", Start: true}); !errors.Is(err, runs.ErrRunsOff) {
		t.Errorf("starting the Engineer with runs off: %v", err)
	}
	if _, err := off.Runs.CreateReviewRequest(t.Context(), e.user, runs.ReviewRequestInput{RepoID: e.repo.ID, Title: "x", Base: "main", Head: "main"}); !errors.Is(err, runs.ErrRunsOff) {
		t.Errorf("requesting a review with runs off: %v", err)
	}
	if _, err := off.Runs.CreateWorkItem(t.Context(), e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "y"}); err != nil {
		t.Errorf("a ticket without a run is fine: %v", err)
	}
}
