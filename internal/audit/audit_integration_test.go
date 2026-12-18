package audit_test

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/audit"
	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type noQueue struct{ runstest.NoQueue }

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir string, files map[string]string, remove ...string) string {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range remove {
		git(t, dir, "rm", "-q", name)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "change")
	return git(t, dir, "rev-parse", "HEAD")
}

// The Auditor's run reports findings; Zunft keeps those whose file and line exist at the audited
// commit, merges those in one file and category, and resolves what the next audit saw fixed or
// whose file is gone.
func TestAudit(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}}, noQueue{}, slog.Default())
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	git(t, remote, "config", "user.email", "t@example.com")
	git(t, remote, "config", "user.name", "T")
	head := commit(t, remote, map[string]string{
		"ledger/client.go": "package ledger\n\nfunc Post() {\n\thttp.Post(url)\n}\n",
		"billing/retry.go": "package billing\n\nfunc Retry() {}\n",
	})
	repo, err := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "payments", Remote: remote})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Runs.RecordSync(ctx, repo.ID, head, nil); err != nil {
		t.Fatal(err)
	}
	summarize(t, pool, repo.ID, head, "done", 1)
	store := findings.New(pool)
	links := relations.New(pool, catalog.New(pool), svc.Runs)
	svc.Audit.WithNeighbours(links.Briefing)
	rec := &audit.Recorder{Audits: svc.Audit, Runs: svc.Runs, Findings: store, Cache: repocache.New(t.TempDir(), nil, time.Minute), Log: slog.Default()}
	limits := audit.AuditLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: time.Hour, Times: 3}}

	// The sweep starts an audit of the repository, one at a time.
	if n, err := svc.Audit.StartAudits(ctx, limits); err != nil || n != 1 {
		t.Fatalf("start: %d, %v", n, err)
	}
	if n, _ := svc.Audit.StartAudits(ctx, limits); n != 0 {
		t.Errorf("a second audit while one runs: %d", n)
	}
	if a, err := svc.Audit.AuditNow(ctx, lena, repo.ID); err == nil {
		t.Errorf("an audit while one runs must be refused: %+v", a)
	}
	st, _ := svc.Audit.AuditState(ctx, repo.ID)
	if st.Pending == nil || st.Pending.Status != "running" || st.Pending.Commit != head {
		t.Fatalf("state: %+v", st)
	}
	run, _, err := svc.Runs.Start(ctx, *st.Pending.RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Runs.Briefing(ctx, run)
	if err != nil || b.Role != "auditor" || !b.ReadOnly || b.Head != head || !strings.Contains(b.Prompt, "report_finding") || strings.Contains(b.Prompt, "## Open findings") ||
		strings.Contains(b.Prompt, "## Dismissed findings") || strings.Contains(b.Prompt, "## Related repositories") {
		t.Fatalf("briefing: %+v, %v", b, err)
	}

	if _, err := svc.Audit.ReportFinding(ctx, run, audit.AuditFinding{Category: "style", Severity: "huge", Title: "x", Path: "/etc/passwd"}); err == nil ||
		!strings.Contains(err.Error(), "category") || !strings.Contains(err.Error(), "severity") || !strings.Contains(err.Error(), "path") {
		t.Errorf("a bad finding is refused with every problem: %v", err)
	}
	report := func(f audit.AuditFinding) {
		t.Helper()
		if _, err := svc.Audit.ReportFinding(ctx, run, f); err != nil {
			t.Fatal(err)
		}
	}
	report(audit.AuditFinding{Category: "reliability", Severity: "high", Title: "Ledger calls have no timeout", Explanation: "http.Post without a client timeout blocks forever when ledger-api hangs.", Fix: "Use a client with a 2 s timeout.", Path: "ledger/client.go", Line: 4, Services: []string{"billing-api"}})
	report(audit.AuditFinding{Category: "reliability", Severity: "medium", Title: "Ledger errors are ignored", Explanation: "The result of http.Post isn't checked, so failed postings go unnoticed.", Path: "./ledger/client.go", Line: 4})
	report(audit.AuditFinding{Category: "testing", Severity: "low", Title: "Retry has no tests at all", Explanation: "Retry's behaviour isn't covered by any test in the package.", Path: "billing/retry.go", Line: 3})
	report(audit.AuditFinding{Category: "security", Severity: "high", Title: "Secrets in the config file", Explanation: "The config holds the bank API's key in plain text.", Path: "config/prod.yaml", Line: 2})
	report(audit.AuditFinding{Category: "testing", Severity: "low", Title: "A line that isn't there", Explanation: "This one points past the end of the file it names.", Path: "billing/retry.go", Line: 40})
	if err := svc.Audit.SubmitAudit(ctx, run, "Read the ledger client and the billing retry."); err != nil {
		t.Fatal(err)
	}
	if err := svc.Audit.SubmitAudit(ctx, run, "Read the ledger client and the billing retry."); err == nil {
		t.Error("a second submit must be refused")
	}
	run, _ = svc.Runs.Finish(ctx, run.ID, enum.RunSucceeded, "")
	if err := rec.Record(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := rec.Record(ctx, run); err != nil {
		t.Errorf("recording twice is a no-op: %v", err)
	}
	st, _ = svc.Audit.AuditState(ctx, repo.ID)
	if st.Latest == nil || st.Latest.Found != 2 || st.Latest.Dropped != 2 || st.Pending != nil || st.Latest.Note == "" {
		t.Fatalf("after the audit: %+v", st)
	}
	open, _ := store.OpenInRepo(ctx, repo.ID)
	if len(open) != 2 {
		t.Fatalf("open findings: %+v", open)
	}
	var ledger, retry findings.Finding
	for _, f := range open {
		switch f.Evidence[0].Path {
		case "ledger/client.go":
			ledger = f
		case "billing/retry.go":
			retry = f
		}
	}
	if ledger.Detector != "auditor:reliability" || ledger.Domain != "code" || ledger.Severity != "high" ||
		!strings.Contains(ledger.Explanation, "Also at line 4: Ledger errors are ignored") || ledger.RunID == nil || *ledger.RunID != run.ID ||
		ledger.Evidence[0].Line != 4 || ledger.Evidence[0].Commit != head || len(ledger.Services) != 1 {
		t.Errorf("the ledger finding: %+v", ledger)
	}
	// Each report keeps the code around its line, as Zunft read it at the commit.
	if len(ledger.Evidence) != 2 || ledger.Evidence[0].SnippetStart != 1 ||
		ledger.Evidence[0].Snippet != "package ledger\n\nfunc Post() {\n\thttp.Post(url)\n}" {
		t.Errorf("the ledger finding's evidence: %+v", ledger.Evidence)
	}

	// An engineer dismisses one finding, and the repository that deploys this one is linked: the
	// next briefing names both (D88).
	if _, err := store.Decide(ctx, lena, retry.ID, enum.FindingDismissed, "Retries are the caller's job in this codebase."); err != nil {
		t.Fatal(err)
	}
	deploy, err := dbq.New(pool).InsertRepo(ctx, dbq.InsertRepoParams{Name: "payments-deploy", Remote: "https://example.com/deploy.git", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := links.Add(ctx, lena, relations.LinkInput{From: deploy.ID, To: repo.ID, Kind: "deploys"}); err != nil {
		t.Fatal(err)
	}

	// The branch moves: billing/retry.go is gone, and the Auditor sees the ledger timeout fixed.
	head2 := commit(t, remote, map[string]string{"ledger/client.go": "package ledger\n\nfunc Post() {\n\tclient.Post(url)\n}\n"}, "billing/retry.go")
	if err := svc.Runs.RecordSync(ctx, repo.ID, head2, nil); err != nil {
		t.Fatal(err)
	}
	limits.Refresh = 0
	if n, err := svc.Audit.StartAudits(ctx, limits); err != nil || n != 1 {
		t.Fatalf("second audit: %d, %v", n, err)
	}
	st, _ = svc.Audit.AuditState(ctx, repo.ID)
	run2, _, _ := svc.Runs.Start(ctx, *st.Pending.RunID)
	b, _ = svc.Runs.Briefing(ctx, run2)
	if !strings.Contains(b.Prompt, "## Open findings") || !strings.Contains(b.Prompt, ledger.ID.String()[:8]) || !strings.Contains(b.Prompt, "(ledger/client.go:4)") {
		t.Errorf("the second briefing lists the open findings:\n%s", b.Prompt)
	}
	if !strings.Contains(b.Prompt, "## Dismissed findings") || !strings.Contains(b.Prompt, "(billing/retry.go:3). Dismissed: Retries are the caller's job in this codebase.") {
		t.Errorf("the second briefing lists the dismissed finding with its reason:\n%s", b.Prompt)
	}
	if !strings.Contains(b.Prompt, "## Related repositories") || !strings.Contains(b.Prompt, "- payments-deploy deploys this repository") ||
		!strings.Contains(b.Prompt, "get_repo_summary") || !strings.Contains(b.Prompt, "read its summary before you report it") {
		t.Errorf("the second briefing names the neighbours:\n%s", b.Prompt)
	}
	// Undone, so the finding is resolved below with its file gone.
	if _, err := store.Decide(ctx, lena, retry.ID, enum.FindingNew, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Audit.ResolveFinding(ctx, run2, "deadbeef", "Not a finding of this repository."); err == nil {
		t.Error("an unknown finding can't be resolved")
	}
	if _, err := svc.Audit.ResolveFinding(ctx, run2, ledger.ID.String()[:8], "The client has a timeout now."); err != nil {
		t.Fatal(err)
	}
	_ = svc.Audit.SubmitAudit(ctx, run2, "Checked the ledger client again.")
	run2, _ = svc.Runs.Finish(ctx, run2.ID, enum.RunSucceeded, "")
	if err := rec.Record(ctx, run2); err != nil {
		t.Fatal(err)
	}
	if open, _ := store.OpenInRepo(ctx, repo.ID); len(open) != 0 {
		t.Errorf("both must be resolved: %+v", open)
	}
	if f, _ := store.Get(ctx, ledger.ID); f.Status != enum.FindingResolved || !strings.Contains(f.Reason, "The client has a timeout now") {
		t.Errorf("seen fixed: %+v", f)
	}
	if f, _ := store.Get(ctx, retry.ID); f.Status != enum.FindingResolved || !strings.Contains(f.Reason, "billing/retry.go is gone") {
		t.Errorf("file gone: %+v", f)
	}

	// Audit now, while nothing runs: it starts at once.
	if a, err := svc.Audit.AuditNow(ctx, lena, repo.ID); err != nil || a.Status != "running" || a.RunID == nil {
		t.Errorf("audit now: %+v, %v", a, err)
	}
}

// summarize records n summaries of a repository at a commit, as the Indexer's runs would have
// left them two hours ago.
func summarize(t *testing.T, pool *pgxpool.Pool, repo uuid.UUID, commit, status string, n int) {
	t.Helper()
	for range n {
		if _, err := pool.Exec(t.Context(), `INSERT INTO repo_summaries (repo_id, commit_sha, status, created_at, finished_at)
			VALUES ($1, $2, $3, now() - interval '2 hours', now() - interval '2 hours')`, repo, commit, status); err != nil {
			t.Fatal(err)
		}
	}
}

// A repository's first audit waits for its first summary (D110): the Auditor's briefing carries
// the summary and the related repositories that follow from it. The sweep doesn't wait where no
// summary is coming: the Indexer gave up at the commit, or doesn't run at all. "Audit now" never
// waits.
func TestFirstAuditWaitsForASummary(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	cfg := agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, Audit: audit.Config{Parallel: 4}}
	svc := agents.New(pool, cfg, noQueue{}, slog.Default())
	limits := audit.AuditLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: time.Hour, Times: 2}}
	head := strings.Repeat("a", 40)
	add := func(name string) runs.Repo {
		t.Helper()
		remote := t.TempDir()
		git(t, remote, "init", "-q", "-b", "main")
		r, err := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: name, Remote: remote})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Runs.RecordSync(ctx, r.ID, head, nil); err != nil {
			t.Fatal(err)
		}
		return r
	}
	pending := func(r runs.Repo) bool {
		t.Helper()
		st, err := svc.Audit.AuditState(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return st.Pending != nil
	}
	waiting, failing, summarized, givenUp := add("waiting"), add("failing"), add("summarized"), add("given-up")
	summarize(t, pool, failing.ID, head, "failed", 1) // the Indexer tries again
	summarize(t, pool, summarized.ID, head, "done", 1)
	summarize(t, pool, givenUp.ID, head, "failed", 3) // more than it retries

	if n, err := svc.Audit.StartAudits(ctx, limits); err != nil || n != 2 {
		t.Fatalf("the sweep starts the summarized repository and the one the Indexer gave up on: %d, %v", n, err)
	}
	if !pending(summarized) || !pending(givenUp) || pending(waiting) || pending(failing) {
		t.Errorf("audits: summarized %v, given up %v, waiting %v, failing %v",
			pending(summarized), pending(givenUp), pending(waiting), pending(failing))
	}

	// A person's "Audit now" doesn't wait for the Indexer.
	if _, err := svc.Audit.AuditNow(ctx, lena, waiting.ID); err != nil || !pending(waiting) {
		t.Errorf("Audit now on a repository without a summary: %v, pending %v", err, pending(waiting))
	}

	// Where the Indexer doesn't run, there is nothing to wait for.
	cfg.Runs.Roles = []string{runs.RoleAuditor}
	alone := agents.New(pool, cfg, noQueue{}, slog.Default())
	if n, err := alone.Audit.StartAudits(ctx, limits); err != nil || n != 1 || !pending(failing) {
		t.Errorf("without the Indexer the sweep audits the rest: %d, %v, pending %v", n, err, pending(failing))
	}
}
