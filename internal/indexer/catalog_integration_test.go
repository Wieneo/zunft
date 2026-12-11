package indexer_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/indexer"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

type noQueue struct{}

func (noQueue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error            { return nil }
func (noQueue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (noQueue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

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
	for name, content := range files {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-q", "-m", "init")
	return dir, run("rev-parse", "HEAD")
}

// The Indexer's services go into the catalog when their evidence holds; a repository that deploys
// an image another one reports is linked to it.
func TestCatalogFromSummaries(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := runs.New(pool, runs.Config{Backend: "process", Harness: "crush", TokenBudget: 1000, AllowLocalRepos: true, SummaryParallel: 2}, noQueue{}, slog.Default())
	cat := catalog.New(pool)
	links := relations.New(pool, cat, svc)
	rec := &indexer.CatalogRecorder{Runs: svc, Catalog: cat, Links: links, Cache: repocache.New(t.TempDir(), nil, time.Minute), Log: slog.Default()}

	code, codeHead := gitRepo(t, map[string]string{"Dockerfile": "FROM scratch\n", ".gitlab-ci.yml": "build: docker push registry.example.com/payments/billing-api\n"})
	deploy, deployHead := gitRepo(t, map[string]string{
		"deploy/billing.yaml":   "kind: Deployment\n",
		"clusters/sources.yaml": "kind: GitRepository\nspec:\n  url: https://git.example.com/payments/billing-api.git\n  url: https://git.example.com/platform/fleet.git\n",
	})
	codeRepo, _ := svc.AddRepo(ctx, lena, runs.RepoInput{Name: "billing-api", Remote: code})
	deployRepo, _ := svc.AddRepo(ctx, lena, runs.RepoInput{Name: "payments-deploy", Remote: deploy})
	_ = svc.RecordSync(ctx, codeRepo.ID, codeHead, nil)
	_ = svc.RecordSync(ctx, deployRepo.ID, deployHead, nil)
	if n, err := svc.StartSummaries(ctx, runs.SummaryLimits{Refresh: time.Hour, Retry: runs.Retry{After: time.Hour, Times: 3}}); err != nil || n != 2 {
		t.Fatalf("start: %d, %v", n, err)
	}
	summarise := func(repo runs.Repo, services []runs.SummaryService, conns ...runs.SummaryConnection) {
		t.Helper()
		st, _ := svc.SummaryState(ctx, repo.ID)
		run, _, err := svc.Start(ctx, *st.Pending.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SubmitSummary(ctx, run, runs.SummaryFields{Purpose: "Bills customers for payments every month.", Kind: "service", Services: services, Connections: conns, Unmatched: []runs.SummaryReference{
			{Reference: "git.example.com/platform/fleet", Kind: "deploys", Path: "clusters/sources.yaml", Line: 1},
			{Reference: "https://git.example.com/platform/gone.git", Kind: "deploys", Path: "clusters/sources.yaml", Line: 40},
		}}); err != nil {
			t.Fatal(err)
		}
		run, _ = svc.Finish(ctx, run.ID, "succeeded", "")
		if err := rec.Record(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	summarise(codeRepo, []runs.SummaryService{{
		Name: "billing-api", Images: runs.TextList{"registry.example.com/payments/billing-api"}, Owners: runs.TextList{"@payments"},
		Evidence: runs.TextList{"Dockerfile"},
	}})
	summarise(deployRepo, []runs.SummaryService{
		{
			Name: "Billing API", Workloads: runs.TextList{"payments/Deployment/billing", "Deployment/billing-worker"},
			Images: runs.TextList{"registry.example.com/payments/billing-api:1.4.2"}, DependsOn: runs.TextList{"ledger-api"},
			Evidence: runs.TextList{"deploy/missing.yaml", "deploy/billing.yaml"},
		},
		{Name: "ghost", Workloads: runs.TextList{"payments/Deployment/ghost"}, Evidence: runs.TextList{"deploy/ghost.yaml"}},
	},
		// Cited a line off: found by its quote on line 3.
		runs.SummaryConnection{To: "billing-api", Kind: "deploys", Path: "clusters/sources.yaml", Line: 9, Quote: "url: https://git.example.com/payments/billing-api.git", Note: "A Flux source for billing-api."},
		// The quote isn't in the file, or the file isn't there: left out.
		runs.SummaryConnection{To: "billing-api", Kind: "calls", Path: "deploy/billing.yaml", Line: 1, Quote: "http://billing-api.payments.svc"},
		runs.SummaryConnection{To: "billing-api", Kind: "library", Path: "deploy/nowhere.yaml", Line: 1, Quote: "billing-api-client"},
	)

	// The connections found by their quote are links, on the line where the quote is, with the
	// line as Zunft read it; the references too, found by their text. The others are left out.
	view, err := links.ForRepo(ctx, deployRepo.ID)
	if err != nil {
		t.Fatal(err)
	}
	var agent []string
	for _, l := range view.Links {
		for _, e := range l.Evidence {
			if e.Origin == "agent" && e.Line > 0 {
				agent = append(agent, fmt.Sprintf("%s %s:%d %s", l.Kind, e.Path, e.Line, e.Excerpt))
			}
		}
	}
	if len(agent) != 1 || agent[0] != "deploys clusters/sources.yaml:3 url: https://git.example.com/payments/billing-api.git" {
		t.Errorf("links from connections: %v", agent)
	}
	if len(view.Unknown) != 1 || view.Unknown[0].Line != 4 || view.Unknown[0].Excerpt != "url: https://git.example.com/platform/fleet.git" {
		t.Errorf("references: %+v", view.Unknown)
	}

	s, err := cat.Get(ctx, "billing-api")
	if err != nil {
		t.Fatal(err)
	}
	facts := map[string]catalog.Fact{}
	for _, f := range s.Facts {
		facts[f.Kind+" "+f.Value] = f
	}
	for _, want := range []string{
		"repo billing-api", "repo payments-deploy", "owner @payments", "image registry.example.com/payments/billing-api",
		"workload payments/Deployment/billing", "workload -/Deployment/billing-worker", "depends_on ledger-api",
	} {
		f, ok := facts[want]
		if !ok {
			t.Errorf("billing-api lacks %q: %+v", want, s.Facts)
			continue
		}
		if f.Origin != "agent" || f.Status != "active" {
			t.Errorf("%q: origin %s, status %s", want, f.Origin, f.Status)
		}
	}
	if f := facts["workload payments/Deployment/billing"]; f.Path != "deploy/billing.yaml" || f.Repo != "payments-deploy" {
		t.Errorf("the evidence that holds: %+v", f)
	}
	if _, err := cat.Get(ctx, "ghost"); err == nil {
		t.Error("a service without evidence in the repository must be left out")
	}
	// The deployed service belongs to the repository that builds its image too: on billing-api's
	// page, it runs as billing-api's workloads.
	if f, ok := facts["repo billing-api"]; !ok || f.Rule == "" {
		t.Errorf("link: %+v", f)
	}
}
