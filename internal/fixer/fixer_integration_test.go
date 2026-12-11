package fixer_test

import (
	"context"
	"log/slog"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/findings"
	"zunft/internal/fixer"
	"zunft/internal/relations"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

type noQueue struct{}

func (noQueue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error            { return nil }
func (noQueue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (noQueue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// When the model has room, the Engineer fixes the most severe open finding nobody took on, one
// at a time; the Compactor goes first where a related repository could handle a finding (D95).
func TestFixer(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := runs.New(pool, runs.Config{Backend: "process", Harness: "crush", TokenBudget: 1000, EngineerTimeout: time.Hour, AllowLocalRepos: true}, noQueue{}, slog.Default())
	billing, _ := svc.AddRepo(ctx, lena, runs.RepoInput{Name: "payments/billing-api", Remote: gitRepo(t)})
	deploy, _ := svc.AddRepo(ctx, lena, runs.RepoInput{Name: "payments/payments-deploy", Remote: gitRepo(t)})
	ledger, _ := svc.AddRepo(ctx, lena, runs.RepoInput{Name: "payments/ledger", Remote: gitRepo(t)})
	links := relations.New(pool, catalog.New(pool), svc)
	if err := links.Add(ctx, lena, relations.LinkInput{From: deploy.ID, To: billing.ID, Kind: "deploys"}); err != nil {
		t.Fatal(err)
	}

	store := findings.New(pool)
	report := func(repo runs.Repo, rs ...findings.Result) {
		t.Helper()
		dets := map[string]bool{}
		for _, r := range rs {
			dets[r.Detector] = true
		}
		var ds []string
		for d := range dets {
			ds = append(ds, d)
		}
		if _, _, err := store.Report(ctx, ds, &repo.ID, rs); err != nil {
			t.Fatal(err)
		}
	}
	finding := func(category, severity, title string) findings.Result {
		return findings.Result{
			Detector: "auditor:" + category, Fingerprint: title, Domain: "code", Severity: severity, Title: title,
			Explanation: "Seen in the code.", Fix: "Check the length first.",
			Evidence: []findings.Evidence{{Label: "the slice is indexed", Path: "stats/median.go", Line: 12}},
		}
	}
	// ledger has no neighbours; billing-api is deployed by payments-deploy.
	report(ledger,
		finding("correctness", "medium", "Median panics on an empty slice"),
		finding("correctness", "low", "A comment is out of date"),
		finding("correctness", "high", "Totals overflow int32"),
		finding("reliability", "high", "A person made a task of this"),
	)
	report(billing, finding("operations", "high", "The container has no resource limits"))
	byTitle := map[string]findings.Finding{}
	for _, repo := range []runs.Repo{ledger, billing} {
		open, _ := store.OpenInRepo(ctx, repo.ID)
		for _, f := range open {
			byTitle[f.Title] = f
		}
	}
	taken := byTitle["A person made a task of this"].ID
	if _, err := svc.CreateWorkItem(ctx, lena, runs.WorkItemInput{RepoID: ledger.ID, Title: "Handle it", Finding: &taken}); err != nil {
		t.Fatal(err)
	}

	idle := false
	fx := &fixer.Service{Runs: svc, Relations: links, Parallel: 1, CompactorOn: true, Log: slog.Default(),
		Idle: func(context.Context) (bool, error) { return idle, nil }}

	// A busy model: nothing starts.
	if ok, err := fx.Sweep(ctx); ok || err != nil {
		t.Fatalf("while busy: %v, %v", ok, err)
	}
	// Room: the most severe, oldest finding first; billing-api's waits for the Compactor.
	idle = true
	if ok, err := fx.Sweep(ctx); !ok || err != nil {
		t.Fatalf("with room: %v, %v", ok, err)
	}
	items, _ := svc.ListWorkItems(ctx, 10)
	wi := items[0]
	if !wi.Automatic || wi.FindingID == nil || *wi.FindingID != byTitle["Totals overflow int32"].ID || wi.Title != "Totals overflow int32" ||
		!strings.Contains(wi.Description, "How to fix it: Check the length first.") || !strings.Contains(wi.Description, "- stats/median.go:12: the slice is indexed") ||
		!strings.Contains(wi.Description, "change nothing and say why") || wi.LatestRun == nil || wi.LatestRun.Status != "queued" || wi.Base != "main" {
		t.Fatalf("the fix: %+v", wi)
	}
	if f, _ := store.Get(ctx, byTitle["Totals overflow int32"].ID); f.Task == nil || !f.Task.Automatic || f.Task.RunStatus != "queued" || f.Status != "new" {
		t.Errorf("the finding's task: %+v (%s)", f.Task, f.Status)
	}
	// One at a time.
	if ok, _ := fx.Sweep(ctx); ok {
		t.Error("a second fix while one runs")
	}

	// The run fails: the next finding gets its turn, and the failed one is retried as a
	// person's would be, with nobody as its starter.
	if _, err := svc.Finish(ctx, wi.LatestRun.ID, "failed", "The model went away."); err != nil {
		t.Fatal(err)
	}
	if ok, err := fx.Sweep(ctx); !ok || err != nil {
		t.Fatalf("after the first: %v, %v", ok, err)
	}
	items, _ = svc.ListWorkItems(ctx, 10)
	if items[0].FindingID == nil || *items[0].FindingID != byTitle["Median panics on an empty slice"].ID {
		t.Errorf("the second fix: %+v", items[0])
	}
	if _, err := svc.Finish(ctx, items[0].LatestRun.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if n, err := svc.RetryFailed(ctx, runs.Retry{After: time.Nanosecond, Times: 3}); err != nil || n != 1 {
		t.Fatalf("retry: %d, %v", n, err)
	}
	if again, _ := svc.WorkItem(ctx, wi.ID); again.LatestRun == nil || again.LatestRun.Status != "queued" || again.LatestRun.ID == wi.LatestRun.ID {
		t.Errorf("the retried fix: %+v", again.LatestRun)
	}
	if _, err := svc.Finish(ctx, mustLatest(t, svc, wi.ID), "succeeded", ""); err != nil {
		t.Fatal(err)
	}

	// Nothing else qualifies: the low one, the one a person took on, and billing-api's, which
	// waits for the Compactor; without the Compactor, it's next.
	if ok, _ := fx.Sweep(ctx); ok {
		t.Error("a fix for a finding that doesn't qualify")
	}
	fx.CompactorOn = false
	if ok, err := fx.Sweep(ctx); !ok || err != nil {
		t.Fatalf("without the Compactor: %v, %v", ok, err)
	}
	items, _ = svc.ListWorkItems(ctx, 10)
	if items[0].FindingID == nil || *items[0].FindingID != byTitle["The container has no resource limits"].ID {
		t.Errorf("billing-api's fix: %+v", items[0])
	}
}

func mustLatest(t *testing.T, svc *runs.Service, wi uuid.UUID) uuid.UUID {
	t.Helper()
	w, err := svc.WorkItem(t.Context(), wi)
	if err != nil || w.LatestRun == nil {
		t.Fatalf("work item %s: %+v, %v", wi, w, err)
	}
	return w.LatestRun.ID
}
