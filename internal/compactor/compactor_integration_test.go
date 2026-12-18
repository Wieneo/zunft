package compactor_test

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/catalog"
	"zunft/internal/compactor"
	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type noQueue struct{ runstest.NoQueue }

// gitRepo makes a repository with one commit of files, and returns its directory and commit.
func gitRepo(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "T")
	commit := func(files map[string]string) string {
		for name, content := range files {
			p := filepath.Join(dir, name)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		run("add", "-A")
		run("commit", "-q", "-m", "change")
		return run("rev-parse", "HEAD")
	}
	return dir, commit(files)
}

// The Compactor checks the findings a related repository may handle, reads only its neighbours,
// and what it finds waits for an engineer; a finding is checked again only when its neighbourhood
// changes.
func TestCompactor(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, Compactor: compactor.Config{Parallel: 1}}, noQueue{}, slog.Default())
	add := func(name string, files map[string]string) (runs.Repo, string, string) {
		t.Helper()
		dir, head := gitRepo(t, files)
		r, err := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: name, Remote: dir})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Runs.RecordSync(ctx, r.ID, head, nil); err != nil {
			t.Fatal(err)
		}
		return r, dir, head
	}
	billing, _, _ := add("payments/billing-api", map[string]string{"k8s/deployment.yaml": "kind: Deployment\nspec: {}\n"})
	deploy, _, _ := add("payments/payments-deploy", map[string]string{"billing/values.yaml": "image: billing-api\nresources:\n  limits:\n    memory: 256Mi\n"})
	other, _, _ := add("web/checkout-web", map[string]string{"README.md": "checkout\n"})

	links := relations.New(pool, catalog.New(pool), svc.Runs)
	if err := links.Add(ctx, lena, relations.LinkInput{From: deploy.ID, To: billing.ID, Kind: "deploys"}); err != nil {
		t.Fatal(err)
	}
	store := findings.New(pool)
	finding := func(category, title string) findings.Result {
		return findings.Result{
			Detector: "auditor:" + category, Fingerprint: category + title, Domain: "code", Severity: "medium", Title: title,
			Explanation: "Seen in the manifest.", Evidence: []findings.Evidence{{Label: "k8s/deployment.yaml:2", Repo: billing.Name, Path: "k8s/deployment.yaml", Line: 2}},
		}
	}
	if _, _, err := store.Report(ctx, []string{"auditor:operations", "auditor:testing"}, &billing.ID, []findings.Result{
		finding("operations", "The container has no resource limits"),
		finding("operations", "The container has no readiness probe"),
		finding("testing", "The handler has no tests"),
	}); err != nil {
		t.Fatal(err)
	}
	open, _ := store.OpenInRepo(ctx, billing.ID)
	byTitle := map[string]findings.Finding{}
	for _, f := range open {
		byTitle[f.Title] = f
	}
	limits, probe := byTitle["The container has no resource limits"], byTitle["The container has no readiness probe"]

	cmp := &compactor.Planner{Compactor: svc.Compactor, Relations: links, Findings: store, Retry: runs.Retry{After: time.Hour, Times: 3}, Log: slog.Default()}
	rec := &compactor.Recorder{Compactor: svc.Compactor, Runs: svc.Runs, Findings: store, Cache: repocache.New(t.TempDir(), nil, time.Minute), Log: slog.Default()}

	// The sweep checks billing-api's two operations findings, not the testing one, and may read
	// what deploys it; payments-deploy has no findings, checkout-web no neighbours.
	if n, err := cmp.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	if n, _ := cmp.Sweep(ctx); n != 0 {
		t.Errorf("a second check while one runs: %d", n)
	}
	all, _ := svc.Runs.ListRuns(ctx, 10)
	var run runs.Run
	for _, r := range all {
		if r.Role == "compactor" {
			run = r
		}
	}
	if run.RepoID != billing.ID {
		t.Fatalf("Compactor run: %+v", run)
	}
	comp, err := svc.Compactor.CompactionOfRun(ctx, run.ID)
	if err != nil || len(comp.Findings) != 2 {
		t.Fatalf("compaction: %+v, %v", comp, err)
	}
	if ok, _ := svc.Runs.MayFetch(ctx, run, deploy.ID); !ok {
		t.Error("the Compactor run may fetch what deploys its repository")
	}
	if ok, _ := svc.Runs.MayFetch(ctx, run, other.ID); ok {
		t.Error("the Compactor run may not fetch an unrelated repository")
	}

	run, _, err = svc.Runs.Start(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Runs.Briefing(ctx, run)
	if err != nil || b.Role != "compactor" || !b.ReadOnly ||
		!strings.Contains(b.Prompt, limits.ID.String()[:8]) || strings.Contains(b.Prompt, "The handler has no tests") ||
		!strings.Contains(b.Prompt, "- payments/payments-deploy: deploys this repository") ||
		!strings.Contains(b.Prompt, "Checked out at `../neighbours/payments/payments-deploy`.") || len(b.Reads) != 1 {
		t.Fatalf("briefing (%v):\n%s", err, b.Prompt)
	}

	// Judgements: checked as they come, the evidence when the run ended.
	if _, err := svc.Compactor.JudgeFinding(ctx, run, compactor.Judged{Verdict: "elsewhere", Reason: "Limits are set where it's deployed.", Repo: "web/checkout-web", Path: "x", Line: 1}, limits.ID.String()[:8]); err == nil ||
		!strings.Contains(err.Error(), "repo") {
		t.Errorf("an unrelated repository must be refused: %v", err)
	}
	if _, err := svc.Compactor.JudgeFinding(ctx, run, compactor.Judged{Verdict: "maybe", Reason: "x"}, "deadbeef"); err == nil ||
		!strings.Contains(err.Error(), "finding") || !strings.Contains(err.Error(), "verdict") || !strings.Contains(err.Error(), "reason") {
		t.Errorf("every problem at once: %v", err)
	}
	if _, err := svc.Compactor.JudgeFinding(ctx, run, compactor.Judged{Verdict: "elsewhere", Reason: "payments-deploy sets requests and limits for billing-api.", Repo: "payments/payments-deploy", Path: "billing/values.yaml", Line: 3}, limits.ID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Compactor.JudgeFinding(ctx, run, compactor.Judged{Verdict: "elsewhere", Reason: "The chart adds a readiness probe.", Repo: "payments/payments-deploy", Path: "billing/probes.yaml", Line: 4}, probe.ID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	if err := svc.Compactor.SubmitCompaction(ctx, run, "Read payments-deploy's values for billing-api."); err != nil {
		t.Fatal(err)
	}
	run, _ = svc.Runs.Finish(ctx, run.ID, enum.RunSucceeded, "")
	if err := rec.Record(ctx, run); err != nil {
		t.Fatal(err)
	}
	if comp, _ = svc.Compactor.CompactionOfRun(ctx, run.ID); comp.Status != "done" {
		t.Errorf("the check: %+v", comp)
	}
	limits, _ = store.Get(ctx, limits.ID)
	probe, _ = store.Get(ctx, probe.ID)
	if j := limits.Judgement; j == nil || j.Verdict != "elsewhere" || j.Status != "pending" || j.Evidence == nil ||
		j.Evidence.Repo != "payments/payments-deploy" || !strings.Contains(j.Evidence.Snippet, "memory: 256Mi") {
		t.Errorf("the limits judgement: %+v", limits.Judgement)
	}
	// A file that isn't there makes the judgement unsure.
	if j := probe.Judgement; j == nil || j.Verdict != "unsure" || j.Status != "noted" || !strings.Contains(j.Reason, "couldn't find billing/probes.yaml:4") {
		t.Errorf("the probe judgement: %+v", probe.Judgement)
	}
	pending, _ := store.Pending(ctx)
	if len(pending) != 1 || pending[0].Finding.ID != limits.ID {
		t.Errorf("pending: %+v", pending)
	}

	// Nothing to check again in the same neighbourhood; accepting dismisses with the reason.
	if n, _ := cmp.Sweep(ctx); n != 0 {
		t.Errorf("checked again in the same neighbourhood: %d", n)
	}
	f, err := store.AcceptJudgement(ctx, lena, limits.Judgement.ID)
	if err != nil || f.Status != enum.FindingDismissed || !strings.Contains(f.Reason, "Handled in payments/payments-deploy (billing/values.yaml:3)") {
		t.Fatalf("accept: %+v, %v", f, err)
	}

	// payments-deploy moves on: the probe finding is checked again, the dismissed one isn't.
	head := strings.TrimSpace(gitIn(t, deploy.Remote, "commit", "-q", "--allow-empty", "-m", "bump"))
	_ = head
	newHead := strings.TrimSpace(gitIn(t, deploy.Remote, "rev-parse", "HEAD"))
	if err := svc.Runs.RecordSync(ctx, deploy.ID, newHead, nil); err != nil {
		t.Fatal(err)
	}
	if n, err := cmp.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("after the neighbour moved: %d, %v", n, err)
	}
	all, _ = svc.Runs.ListRuns(ctx, 10)
	var again runs.Run
	for _, r := range all {
		if r.Role == "compactor" && r.ID != run.ID {
			again = r
		}
	}
	comp, _ = svc.Compactor.CompactionOfRun(ctx, again.ID)
	if len(comp.Findings) != 1 || comp.Findings[0] != probe.ID {
		t.Errorf("the second check: %+v", comp.Findings)
	}
	// "Check now" while it runs is refused.
	if _, err := cmp.CheckNow(ctx, lena, billing.ID); err == nil {
		t.Error("a check while one runs must be refused")
	}

	// The second check finds the probe handled in the chart's values; the engineer keeps it (D94).
	again, _, err = svc.Runs.Start(ctx, again.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Compactor.JudgeFinding(ctx, again, compactor.Judged{Verdict: "elsewhere", Reason: "The chart's values cover billing-api's container.", Repo: "payments/payments-deploy", Path: "billing/values.yaml", Line: 4}, probe.ID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	if err := svc.Compactor.SubmitCompaction(ctx, again, "Read payments-deploy's values for billing-api."); err != nil {
		t.Fatal(err)
	}
	again, _ = svc.Runs.Finish(ctx, again.ID, enum.RunSucceeded, "")
	if err := rec.Record(ctx, again); err != nil {
		t.Fatal(err)
	}
	if probe, _ = store.Get(ctx, probe.ID); probe.Judgement == nil || probe.Judgement.Status != "pending" {
		t.Fatalf("the probe judgement: %+v", probe.Judgement)
	}
	if err := store.KeepJudgement(ctx, lena, probe.Judgement.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.KeepJudgement(ctx, lena, probe.Judgement.ID); err == nil {
		t.Error("a judgement is decided once")
	}

	// payments-deploy moves on, the line the engineer rejected one further down, and the Auditor
	// reports two more findings: the sweep checks those, not the kept one.
	if err := os.WriteFile(filepath.Join(deploy.Remote, "billing/values.yaml"), []byte("# billing-api\nimage: billing-api\nresources:\n  limits:\n    memory: 256Mi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, deploy.Remote, "commit", "-q", "-am", "comment")
	if err := svc.Runs.RecordSync(ctx, deploy.ID, strings.TrimSpace(gitIn(t, deploy.Remote, "rev-parse", "HEAD")), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Report(ctx, []string{"auditor:operations"}, &billing.ID, []findings.Result{
		finding("operations", "The container has no resource limits"),
		finding("operations", "The container has no readiness probe"),
		finding("operations", "The container runs as root"),
		finding("operations", "The container has no liveness probe"),
	}); err != nil {
		t.Fatal(err)
	}
	open, _ = store.OpenInRepo(ctx, billing.ID)
	for _, f := range open {
		byTitle[f.Title] = f
	}
	root, liveness := byTitle["The container runs as root"], byTitle["The container has no liveness probe"]
	if n, err := cmp.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("after the Auditor: %d, %v", n, err)
	}
	third := latestCompactorRun(t, svc)
	comp, _ = svc.Compactor.CompactionOfRun(ctx, third.ID)
	if len(comp.Findings) != 2 || slices.Contains(comp.Findings, probe.ID) {
		t.Fatalf("the third check: %v (probe %s)", comp.Findings, probe.ID)
	}

	// While it runs, an engineer dismisses one finding, and the other gets two judgements that
	// wait (as when a run is recorded twice): neither is recorded again.
	third, _, _ = svc.Runs.Start(ctx, third.ID)
	for _, f := range []findings.Finding{root, liveness} {
		if _, err := svc.Compactor.JudgeFinding(ctx, third, compactor.Judged{Verdict: "holds", Reason: "Nothing related sets it."}, f.ID.String()[:8]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Decide(ctx, lena, root.ID, enum.FindingDismissed, "The base image drops root."); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.AddJudgement(ctx, findings.NewJudgement{FindingID: liveness.ID, CompactionID: comp.ID, Verdict: "elsewhere", Reason: "The chart adds one.", ContextKey: comp.ContextKey}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Compactor.SubmitCompaction(ctx, third, "Read payments-deploy's values for billing-api."); err != nil {
		t.Fatal(err)
	}
	third, _ = svc.Runs.Finish(ctx, third.ID, enum.RunSucceeded, "")
	if err := rec.Record(ctx, third); err != nil {
		t.Fatal(err)
	}
	if root, _ = store.Get(ctx, root.ID); root.Judgement != nil {
		t.Errorf("a finding dismissed while the check ran was judged: %+v", root.Judgement)
	}
	if liveness, _ = store.Get(ctx, liveness.ID); liveness.Judgement == nil || liveness.Judgement.Verdict != "elsewhere" {
		t.Errorf("a finding that waits was judged again: %+v", liveness.Judgement)
	}
	// Accepting one settles both, and dismisses the finding with it.
	pending, _ = store.Pending(ctx)
	if len(pending) != 2 {
		t.Fatalf("pending: %d", len(pending))
	}
	if f, err := store.AcceptJudgement(ctx, lena, pending[0].Judgement.ID); err != nil || f.Status != enum.FindingDismissed {
		t.Fatalf("accept: %+v, %v", f, err)
	}
	if pending, _ = store.Pending(ctx); len(pending) != 0 {
		t.Errorf("still pending after accepting: %+v", pending)
	}

	// Check findings checks the kept one again, with the place the engineer rejected; citing it
	// again, moved a line down, leaves the engineer's decision standing.
	if _, err := cmp.CheckNow(ctx, lena, billing.ID); err != nil {
		t.Fatal(err)
	}
	fourth := latestCompactorRun(t, svc)
	if comp, _ = svc.Compactor.CompactionOfRun(ctx, fourth.ID); len(comp.Findings) != 1 || comp.Findings[0] != probe.ID {
		t.Fatalf("Check findings: %v", comp.Findings)
	}
	fourth, _, _ = svc.Runs.Start(ctx, fourth.ID)
	if b, err := svc.Runs.Briefing(ctx, fourth); err != nil ||
		!strings.Contains(b.Prompt, "An engineer said it still holds, against payments/payments-deploy billing/values.yaml:4") {
		t.Fatalf("briefing (%v):\n%s", err, b.Prompt)
	}
	if _, err := svc.Compactor.JudgeFinding(ctx, fourth, compactor.Judged{Verdict: "elsewhere", Reason: "The chart's values cover billing-api's container.", Repo: "payments/payments-deploy", Path: "billing/values.yaml", Line: 5}, probe.ID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	if err := svc.Compactor.SubmitCompaction(ctx, fourth, "Read payments-deploy's values for billing-api."); err != nil {
		t.Fatal(err)
	}
	fourth, _ = svc.Runs.Finish(ctx, fourth.ID, enum.RunSucceeded, "")
	rec.Cache = repocache.New(t.TempDir(), nil, time.Minute) // fetches payments-deploy's new commit
	if err := rec.Record(ctx, fourth); err != nil {
		t.Fatal(err)
	}
	if probe, _ = store.Get(ctx, probe.ID); probe.Judgement == nil || probe.Judgement.Status != "kept" {
		t.Errorf("the rejected place came back: %+v", probe.Judgement)
	}
	if pending, _ = store.Pending(ctx); len(pending) != 0 {
		t.Errorf("pending: %+v", pending)
	}
}

// latestCompactorRun is the newest Compactor run.
func latestCompactorRun(t *testing.T, svc agents.Set) runs.Run {
	t.Helper()
	all, _ := svc.Runs.ListRuns(t.Context(), 20)
	for _, r := range all {
		if r.Role == "compactor" {
			return r
		}
	}
	t.Fatal("no Compactor run")
	return runs.Run{}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}
