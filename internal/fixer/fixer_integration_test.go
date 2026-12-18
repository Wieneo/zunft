package fixer_test

import (
	"context"
	"log/slog"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/fixer"
	"zunft/internal/relations"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type noQueue struct{ runstest.NoQueue }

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

// When the model has room, Zunft fixes the most severe open finding nobody took on, one at a
// time; the Compactor goes first where a related repository could handle a finding (D95). Here
// without the Architect, so the Engineer starts on the finding directly.
func TestFixer(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	billing, _ := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "payments/billing-api", Remote: gitRepo(t)})
	deploy, _ := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "payments/payments-deploy", Remote: gitRepo(t)})
	ledger, _ := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "payments/ledger", Remote: gitRepo(t)})
	links := relations.New(pool, catalog.New(pool), svc.Runs)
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
	if _, err := svc.Engineer.CreateWorkItem(ctx, lena, engineer.WorkItemInput{RepoID: ledger.ID, Title: "Handle it", Finding: &taken}); err != nil {
		t.Fatal(err)
	}

	idle := false
	fx := &fixer.Service{Engineer: svc.Engineer, Relations: links, Parallel: 1, CompactorOn: true, Log: slog.Default(),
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
	items, _ := svc.Engineer.ListWorkItems(ctx, 10)
	wi := items[0]
	if !wi.Automatic || wi.FindingID == nil || *wi.FindingID != byTitle["Totals overflow int32"].ID || wi.Title != "Totals overflow int32" ||
		!strings.Contains(wi.Description, "How to fix it: Check the length first.") || !strings.Contains(wi.Description, "- stats/median.go:12: the slice is indexed") ||
		!strings.Contains(wi.Description, "change nothing and say why") || wi.LatestRun == nil || wi.LatestRun.Status != enum.RunQueued || wi.Base != "main" {
		t.Fatalf("the fix: %+v", wi)
	}
	if f, _ := store.Get(ctx, byTitle["Totals overflow int32"].ID); f.Task == nil || !f.Task.Automatic || f.Task.RunStatus != enum.RunQueued || f.Status != enum.FindingNew {
		t.Errorf("the finding's task: %+v (%s)", f.Task, f.Status)
	}
	// One at a time.
	if ok, _ := fx.Sweep(ctx); ok {
		t.Error("a second fix while one runs")
	}

	// The run fails: the next finding gets its turn, and the failed one is retried as a
	// person's would be, with nobody as its starter.
	if _, err := svc.Runs.Finish(ctx, wi.LatestRun.ID, enum.RunFailed, "The model went away."); err != nil {
		t.Fatal(err)
	}
	if ok, err := fx.Sweep(ctx); !ok || err != nil {
		t.Fatalf("after the first: %v, %v", ok, err)
	}
	items, _ = svc.Engineer.ListWorkItems(ctx, 10)
	if items[0].FindingID == nil || *items[0].FindingID != byTitle["Median panics on an empty slice"].ID {
		t.Errorf("the second fix: %+v", items[0])
	}
	if _, err := svc.Runs.Finish(ctx, items[0].LatestRun.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if n, err := svc.Engineer.RetryTickets(ctx, runs.Retry{After: time.Nanosecond, Times: 3}); err != nil || n != 1 {
		t.Fatalf("retry: %d, %v", n, err)
	}
	if again, _ := svc.Engineer.WorkItem(ctx, wi.ID); again.LatestRun == nil || again.LatestRun.Status != enum.RunQueued || again.LatestRun.ID == wi.LatestRun.ID {
		t.Errorf("the retried fix: %+v", again.LatestRun)
	}
	if _, err := svc.Runs.Finish(ctx, mustLatest(t, svc, wi.ID), enum.RunSucceeded, ""); err != nil {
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
	items, _ = svc.Engineer.ListWorkItems(ctx, 10)
	if items[0].FindingID == nil || *items[0].FindingID != byTitle["The container has no resource limits"].ID {
		t.Errorf("billing-api's fix: %+v", items[0])
	}
}

// With the Architect, a fix starts with its plan like every case (D112): the finding's case gets
// a design nobody asked for, and the plan counts as the one fix at work. Its ticket is the
// finding's and Zunft's own, and the next finding waits until that is through.
func TestPlannedFix(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{
		Runs:      runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true},
		Architect: architect.Config{Timeout: time.Hour},
		Engineer:  engineer.Config{Timeout: time.Hour},
	}, noQueue{}, slog.Default())
	ledger, _ := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "ledger", Remote: gitRepo(t)})
	store := findings.New(pool)
	result := func(severity, title string) findings.Result {
		return findings.Result{
			Detector: "auditor:correctness", Fingerprint: title, Domain: "code", Severity: severity, Title: title,
			Explanation: "Seen in the code.", Fix: "Check the length first.",
			Evidence: []findings.Evidence{{Label: "the slice is indexed", Path: "stats/median.go", Line: 12}},
		}
	}
	if _, _, err := store.Report(ctx, []string{"auditor:correctness"}, &ledger.ID, []findings.Result{
		result("medium", "Median panics on an empty slice"), result("high", "Totals overflow int32"),
	}); err != nil {
		t.Fatal(err)
	}
	fx := &fixer.Service{Architect: svc.Architect, Engineer: svc.Engineer, Relations: relations.New(pool, catalog.New(pool), svc.Runs), Parallel: 1, Log: slog.Default(),
		Idle: func(context.Context) (bool, error) { return true, nil }}
	design := func(title string) architect.Design {
		t.Helper()
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT id FROM designs WHERE title = $1`, title).Scan(&id); err != nil {
			t.Fatalf("no design %q: %v", title, err)
		}
		d, err := svc.Architect.Design(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	if ok, err := fx.Sweep(ctx); !ok || err != nil {
		t.Fatalf("with room: %v, %v", ok, err)
	}
	d := design("Totals overflow int32")
	if d.Status != enum.DesignDrafting || d.CreatedBy != "" || d.FindingID == nil || d.LatestRun == nil || d.LatestRun.Role != "architect" || !strings.Contains(d.Ask, "How to fix it: Check the length first.") {
		t.Fatalf("the fix's design: %+v", d)
	}
	if items, _ := svc.Engineer.ListWorkItems(ctx, 10); len(items) != 0 {
		t.Fatalf("no ticket before the plan: %+v", items)
	}
	if ok, _ := fx.Sweep(ctx); ok {
		t.Error("a second fix while the first is planned")
	}

	// The plan, with every quote found: its ticket starts, for the finding and for nobody.
	run, _, err := svc.Runs.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Architect.SubmitDesign(ctx, run, architect.DesignInput{
		Summary: "The total is an int32.", Recommended: 0,
		Options: []architect.DesignOption{{Title: "Use int64", Approach: "Widen the total.", Evidence: []architect.DesignEvidence{{Repo: "ledger", Path: "stats/median.go", Line: 12, Quote: "var total int32"}}}},
		Tickets: []architect.DesignTicket{{Title: "Widen the total", Repo: "ledger", Description: "Use int64.", Done: []string{"Large totals add up"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	tc, err := svc.Architect.DesignRunEnded(ctx, run)
	if err != nil || tc == nil {
		t.Fatalf("to check: %+v, %v", tc, err)
	}
	found := true
	tc.Version.Options[0].Evidence[0].Found = &found
	if err := svc.Architect.ProposeDesign(ctx, tc.Version.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}
	items, _ := svc.Engineer.ListWorkItems(ctx, 10)
	if len(items) != 1 || !items[0].Automatic || items[0].FindingID == nil || *items[0].FindingID != *d.FindingID || items[0].CaseID != d.CaseID ||
		items[0].LatestRun == nil || items[0].LatestRun.Role != "engineer" {
		t.Fatalf("the fix's ticket: %+v", items)
	}
	if ok, _ := fx.Sweep(ctx); ok {
		t.Error("a second fix while the Engineer works on the first")
	}
	if _, err := svc.Runs.Finish(ctx, items[0].LatestRun.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := fx.Sweep(ctx); !ok || err != nil {
		t.Fatalf("the next finding: %v, %v", ok, err)
	}
	if next := design("Median panics on an empty slice"); next.Status != enum.DesignDrafting {
		t.Errorf("the next fix's design: %+v", next)
	}
}

func mustLatest(t *testing.T, svc agents.Set, wi uuid.UUID) uuid.UUID {
	t.Helper()
	w, err := svc.Engineer.WorkItem(t.Context(), wi)
	if err != nil || w.LatestRun == nil {
		t.Fatalf("work item %s: %+v, %v", wi, w, err)
	}
	return w.LatestRun.ID
}
