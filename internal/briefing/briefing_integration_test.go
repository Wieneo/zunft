package briefing_test

import (
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/briefing"
	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/findings"
	"zunft/internal/jira"
	"zunft/internal/jira/jiratest"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/secretbox"
	"zunft/internal/testdb"
)

type noQueue struct{ runstest.NoQueue }

func TestBriefing(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "none", AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	repo, err := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "billing-api", Remote: "https://example.com/billing-api.git"})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "Retry ledger calls", Description: "Ledger calls time out under load; retry them."})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Runs.StoreDocs(t.Context(), repo.ID, strings.Repeat("a", 40), []runs.Doc{
		{Path: "AGENTS.md", Content: "Run make test before committing."}, {Path: "README.md", Content: "Billing API."},
	}); err != nil {
		t.Fatal(err)
	}
	cat := catalog.New(pool)
	if _, _, err := cat.Apply(t.Context(), repo.ID, "abc", []catalog.Found{
		{Service: "billing-api", Kind: "repo", Value: "billing-api", Rule: "found-in-repo"},
		{Service: "billing-api", Kind: "owner", Value: "@org/payments", Rule: "codeowners"},
		{Service: "billing-api", Kind: "workload", Value: "payments/Deployment/billing-api", Rule: "k8s-workload"},
		{Service: "checkout", Kind: "depends_on", Value: "billing-api", Rule: "env-url"},
	}); err != nil {
		t.Fatal(err)
	}
	store := findings.New(pool)
	if _, _, err := store.Report(t.Context(), []string{"no-alert-rules"}, nil, []findings.Result{
		{Detector: "no-alert-rules", Fingerprint: "a", Domain: "operations", Severity: "medium", Title: "billing-api has no alert rules", Explanation: "x", Services: []string{"billing-api"}},
		{Detector: "no-alert-rules", Fingerprint: "b", Domain: "operations", Severity: "medium", Title: "other-service has no alert rules", Explanation: "x", Services: []string{"other"}},
	}); err != nil {
		t.Fatal(err)
	}
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	if _, err := mem.Propose(t.Context(), core.UserActor(lena), &lena, memory.ProposeInput{Text: "Ledger calls need a 2s timeout; retry ledger at most twice.", Scope: memory.Personal, Verbatim: true}); err != nil {
		t.Fatal(err)
	}

	b := &briefing.Builder{Runs: svc.Runs, Indexer: svc.Indexer, Engineer: svc.Engineer, Catalog: cat, Findings: store, Memory: mem, BaseURL: "https://zunft.example.com"}
	text, err := b.Build(t.Context(), lena, briefing.Request{Ticket: wi.ID.String()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Ticket: Retry ledger calls",
		"https://zunft.example.com/work/tasks/" + wi.ID.String(),
		"Ledger calls time out under load",
		"- billing-api; owners @org/payments; repositories billing-api; workloads payments/Deployment/billing-api; used by checkout",
		"Run make test before committing.",
		"Ledger calls need a 2s timeout",
		"- medium: billing-api has no alert rules",
		"## Recent tickets in billing-api",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("briefing lacks %q:\n%s", want, text)
		}
	}
	for _, not := range []string{"Billing API.", "other-service"} {
		if strings.Contains(text, not) {
			t.Errorf("briefing has %q, which doesn't belong:\n%s", not, text)
		}
	}
	if _, err := b.Build(t.Context(), lena, briefing.Request{Service: "nope"}); err == nil {
		t.Error("an unknown service must be an error")
	}
	if _, err := b.Build(t.Context(), lena, briefing.Request{}); err == nil {
		t.Error("a briefing needs a ticket, repository or service")
	}
}

// A Jira issue as the ticket: the issue, the repository and services it names, the issues it
// links; and a Zunft ticket's briefing lists the Jira issues it mentions.
func TestBriefingJira(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "none", AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	repo, err := svc.Runs.AddRepo(ctx, lena, runs.RepoInput{Name: "example-org/billing-api", Remote: "https://example.com/billing-api.git"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Runs.StoreDocs(ctx, repo.ID, strings.Repeat("a", 40), []runs.Doc{{Path: "AGENTS.md", Content: "Run make test before committing."}}); err != nil {
		t.Fatal(err)
	}
	cat := catalog.New(pool)
	if _, _, err := cat.Apply(ctx, repo.ID, "abc", []catalog.Found{{Service: "ledger-api", Kind: "workload", Value: "payments/Deployment/ledger-api", Rule: "k8s-workload"}}); err != nil {
		t.Fatal(err)
	}
	fake := httptest.NewServer(jiratest.New("", jiratest.Sample()))
	t.Cleanup(fake.Close)
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	box, _ := secretbox.New(base64.StdEncoding.EncodeToString(k))
	js := jira.New(pool, jira.Config{Box: box, AllowHTTP: true}, slog.Default())
	p, err := js.Add(ctx, lena, jira.Input{URL: fake.URL, Key: "PAY", Token: "pat-1234567890"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	b := &briefing.Builder{Runs: svc.Runs, Indexer: svc.Indexer, Engineer: svc.Engineer, Catalog: cat, Findings: findings.New(pool), Memory: mem, Jira: js}

	text, err := b.Build(ctx, lena, briefing.Request{Ticket: "pay-101"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Jira PAY-101", "PAY-101: billing-api: time out ledger calls after 2 s", "Idempotency-Key",
		"/browse/PAY-101", "Run make test before committing.", "- ledger-api; workloads payments/Deployment/ledger-api",
		"## Jira issues it mentions", "- PAY-117: Idempotency for invoice creation (Story, In Progress)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("briefing lacks %q:\n%s", want, text)
		}
	}
	if _, err := b.Build(ctx, lena, briefing.Request{Ticket: "PAY-999"}); err == nil || !strings.Contains(err.Error(), "search_jira") {
		t.Errorf("an unknown issue: %v", err)
	}

	wi, err := svc.Engineer.CreateWorkItem(ctx, lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "Readiness probe (PAY-125)", Description: "As PAY-125 asks."})
	if err != nil {
		t.Fatal(err)
	}
	text, err = b.Build(ctx, lena, briefing.Request{Ticket: wi.ID.String()})
	if err != nil || !strings.Contains(text, "- PAY-125: Readiness probe for billing-api (Story, To Do)") || strings.Count(text, "PAY-125:") != 1 {
		t.Errorf("a ticket's briefing must list the Jira issue it mentions once:\n%s (%v)", text, err)
	}
}
