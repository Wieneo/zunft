package relations_test

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/relations"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type queue struct{ runstest.NoQueue }

// Links from the catalog, the Go modules and the summaries, and what engineers decide about them.
func TestRelations(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	q := dbq.New(pool)
	repo := func(name string) uuid.UUID {
		t.Helper()
		r, err := q.InsertRepo(ctx, dbq.InsertRepoParams{Name: name, Remote: "https://example.com/" + name + ".git", DefaultBranch: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	billing, ledger, deploy := repo("payments/billing-api"), repo("payments/ledger-api"), repo("payments/payments-deploy")
	lib, web := repo("platform/go-httpclient"), repo("web/checkout-web")
	name := map[uuid.UUID]string{billing: "billing", ledger: "ledger", deploy: "deploy", lib: "lib", web: "web"}

	cat := catalog.New(pool)
	apply := func(id uuid.UUID, found ...catalog.Found) {
		t.Helper()
		if _, _, err := cat.Apply(ctx, id, "c0ffee", found); err != nil {
			t.Fatal(err)
		}
	}
	// The code repositories report what they see: billing-api calls ledger-api.
	apply(billing, catalog.Found{Service: "billing-api", Kind: "depends_on", Value: "ledger-api", Agent: true, Path: "internal/ledger/client.go"})
	apply(ledger, catalog.Found{Service: "ledger-api", Kind: "repo", Value: "payments/ledger-api", Agent: true, Path: "Dockerfile"})
	// The deployment repository runs both; billing-api's link to its code is only a guess.
	apply(deploy,
		catalog.Found{Service: "billing-api", Kind: "repo", Value: "payments/payments-deploy", Agent: true, Path: "billing.yaml"},
		catalog.Found{Service: "billing-api", Kind: "workload", Value: "payments/Deployment/billing-api", Agent: true, Path: "billing.yaml"},
		catalog.Found{Service: "billing-api", Kind: "repo", Value: "payments/billing-api", Guess: true, Rule: "same-image"},
		catalog.Found{Service: "ledger-api", Kind: "repo", Value: "payments/payments-deploy", Agent: true, Path: "ledger.yaml"},
		catalog.Found{Service: "ledger-api", Kind: "workload", Value: "payments/Deployment/ledger-api", Agent: true, Path: "ledger.yaml"})

	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000}}, queue{}, slog.Default())
	links := relations.New(pool, cat, svc.Runs)
	// billing-api uses the shared HTTP client; checkout-web's summary names the ledger's address.
	if err := links.RecordGoModule(ctx, lib, []byte("module example.com/platform/go-httpclient\n\ngo 1.26\n")); err != nil {
		t.Fatal(err)
	}
	if err := links.RecordGoModule(ctx, billing, []byte("module example.com/payments/billing-api\n\nrequire (\n\texample.com/platform/go-httpclient/retry v1.2.0\n\tgithub.com/google/uuid v1.6.0 // indirect\n)\n")); err != nil {
		t.Fatal(err)
	}
	// checkout-web requires the shared client's Python package too, spelled differently.
	if err := links.RecordPython(ctx, lib, map[string][]byte{"pyproject.toml": []byte("[project]\nname = \"acme_http\"\n")}); err != nil {
		t.Fatal(err)
	}
	if err := links.RecordPython(ctx, web, map[string][]byte{"requirements.txt": []byte("Acme-HTTP==1.0  # the client\n")}); err != nil {
		t.Fatal(err)
	}
	var webSummary uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO repo_summaries (repo_id, commit_sha, status, summary, text, finished_at)
		VALUES ($1, 'c0ffee', 'done', '{"kind":"web app","purpose":"The shop''s checkout","uses":["Ledger API at http://ledger-api.payments.svc:8080","Kubernetes","Billing over REST"]}', 'x', now())
		RETURNING id`, web).Scan(&webSummary); err != nil {
		t.Fatal(err)
	}

	got := func() []string {
		t.Helper()
		g, err := links.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range g.Links {
			out = append(out, name[l.From]+" "+l.Kind+" "+name[l.To]+" "+l.Status)
		}
		slices.Sort(out)
		return out
	}
	want := []string{
		"billing calls ledger active",
		"billing library lib active",
		"deploy deploys billing unconfirmed",
		"deploy deploys ledger active",
		"web calls ledger active",
		"web library lib active",
	}
	if g := got(); !slices.Equal(g, want) {
		t.Fatalf("links:\n%v\nwant\n%v", g, want)
	}

	// The briefings: the Auditor learns what deploys a repository first, QA what calls it.
	for role, first := range map[string]string{"auditor": "- payments/payments-deploy deploys this repository", "qa": "- payments/billing-api calls this repository"} {
		text, err := links.Briefing(ctx, ledger, role)
		if err != nil || !strings.HasPrefix(text, first) || strings.Count(text, "\n") != 2 {
			t.Errorf("%s briefing:\n%s\n%v", role, text, err)
		}
	}

	view, err := links.ForRepo(ctx, deploy)
	if err != nil {
		t.Fatal(err)
	}
	var guess *relations.LinkEvidence
	for _, l := range view.Links {
		if l.To == billing {
			guess = &l.Evidence[0]
		}
	}
	if guess == nil || guess.FactID == nil || !guess.Unconfirmed {
		t.Fatalf("the guessed link carries its fact to decide: %+v", view.Links)
	}
	// Confirming the guess confirms the link.
	if _, err := cat.Decide(ctx, lena, *guess.FactID, true); err != nil {
		t.Fatal(err)
	}
	if g := got(); !slices.Contains(g, "deploy deploys billing active") {
		t.Errorf("after confirming: %v", g)
	}

	// The Indexer's briefing lists the other repositories with their addresses, and the services
	// with where their code is (D93).
	known, err := links.Known(ctx, web)
	for _, line := range []string{"This repository is web/checkout-web, at https://example.com/web/checkout-web.git.", "- payments/billing-api — https://example.com/payments/billing-api.git", "- ledger-api — code in payments/ledger-api; deployed by payments/payments-deploy"} {
		if err != nil || !strings.Contains(known, line) {
			t.Errorf("known lacks %q:\n%s\n%v", line, known, err)
		}
	}

	// What checkout-web's summary read: connections by full name, by a service's name and by a
	// repository's own name; one to itself; a name on no list, a reference that could be ours and
	// one that clearly isn't.
	placed, unmatched, err := links.RecordConnections(ctx, web, webSummary, "c0ffee", []relations.Found{
		{To: "payments/billing-api", Kind: "calls", Path: "src/api.ts", Line: 3, Excerpt: "const BILLING = process.env.BILLING_URL", Note: "Calls billing-api."},
		{To: "ledger-api", Kind: "calls", Path: "deploy/web.yaml", Line: 9},
		{To: "go-httpclient", Kind: "library", Path: "package.json", Line: 12},
		// Remote addresses as the Indexer may write them: without scheme or .git, or host:path.
		{To: "example.com/payments/payments-deploy", Kind: "deploys", Path: ".gitlab-ci.yml", Line: 30},
		{To: "git@example.com:payments/ledger-api.git", Kind: "library", Path: "package.json", Line: 13},
		{To: "web/checkout-web", Kind: "deploys", Path: ".gitlab-ci.yml", Line: 1},
		{To: "fleet", Kind: "deploys", Path: ".gitlab-ci.yml", Line: 20},
		{Reference: "git.example.com/platform/infra", Kind: "deploys", Path: "flux/source.yaml", Line: 7},
		{Reference: "oci://ghcr.io/public/charts/podinfo", External: true, Kind: "deploys", Path: "flux/podinfo.yaml", Line: 4},
	})
	if err != nil || placed != 5 || unmatched != 3 {
		t.Fatalf("recorded %d placed, %d unmatched, %v", placed, unmatched, err)
	}
	if g := got(); !slices.Contains(g, "web calls billing active") || !slices.Contains(g, "web deploys deploy active") || !slices.Contains(g, "web library ledger active") {
		t.Errorf("the Indexer's connections: %v", g)
	}
	view, _ = links.ForRepo(ctx, web)
	for _, l := range view.Links {
		if l.To == billing && (len(l.Evidence) != 1 || l.Evidence[0].Origin != "agent" || l.Evidence[0].Line != 3 || l.Evidence[0].Excerpt == "") {
			t.Errorf("evidence of the connection: %+v", l.Evidence)
		}
		if l.To == ledger && l.Kind == "calls" && len(l.Evidence) != 2 {
			t.Errorf("the connection to the service adds to the cluster address: %+v", l.Evidence)
		}
	}
	var unknown []string
	for _, r := range view.Unknown {
		unknown = append(unknown, r.Reference)
	}
	slices.Sort(unknown)
	if !slices.Equal(unknown, []string{"fleet", "git.example.com/platform/infra"}) || len(view.Outside) != 1 {
		t.Errorf("unknown %v, outside %+v", unknown, view.Outside)
	}
	// Engineers answer them: one is the deployment repository, the other isn't ours.
	if err := links.Add(ctx, lena, relations.LinkInput{From: web, To: deploy, Kind: "deploys", Uses: "git.example.com/platform/infra"}); err != nil {
		t.Fatal(err)
	}
	if err := links.NotOurs(ctx, lena, web, "fleet"); err != nil {
		t.Fatal(err)
	}
	view, _ = links.ForRepo(ctx, web)
	if len(view.Unknown) != 0 || len(view.External) != 1 || view.External[0].Uses != "fleet" {
		t.Errorf("after deciding: unknown %+v, external %+v", view.Unknown, view.External)
	}
	if g := got(); !slices.Contains(g, "web deploys deploy active") {
		t.Errorf("the engineer's link: %v", g)
	}
	// What a QA or Engineer run of billing-api may read: what calls it first (D91).
	reads, err := links.Reads(ctx, billing, "qa")
	var names []string
	for _, r := range reads {
		names = append(names, name[r.ID]+" "+r.Relation)
	}
	if err != nil || !slices.Equal(names, []string{
		"web calls this repository; deploys payments/payments-deploy, which deploys this repository", "ledger this repository calls it", "deploy deploys this repository", "lib this repository uses it as a library",
	}) {
		t.Errorf("reads: %v, %v", names, err)
	}

	// Hiding a link takes it off the map but not off the repository's page; undoing shows it.
	if err := links.Hide(ctx, lena, billing, ledger, "calls"); err != nil {
		t.Fatal(err)
	}
	if g := got(); slices.Contains(g, "billing calls ledger active") {
		t.Errorf("hidden link still shown: %v", g)
	}
	view, _ = links.ForRepo(ctx, billing)
	var hiding *uuid.UUID
	for _, l := range view.Links {
		if l.To == ledger && l.Kind == "calls" {
			if l.Status != "hidden" {
				t.Errorf("status = %s, want hidden", l.Status)
			}
			hiding = l.Evidence[len(l.Evidence)-1].LinkID
		}
	}
	if hiding == nil {
		t.Fatal("the hidden link isn't on the repository's page")
	}
	if err := links.Remove(ctx, lena, *hiding); err != nil {
		t.Fatal(err)
	}
	if g := got(); !slices.Contains(g, "billing calls ledger active") {
		t.Errorf("after undoing the hiding: %v", g)
	}
	// A new summary replaces what the previous one read.
	if _, _, err := links.RecordConnections(ctx, web, webSummary, "c0ffee", nil); err != nil {
		t.Fatal(err)
	}
	if g := got(); slices.Contains(g, "web calls billing active") || !slices.Contains(g, "web library lib active") {
		t.Errorf("after an empty summary: %v", g)
	}
	if err := links.Add(ctx, lena, relations.LinkInput{From: web, To: web, Kind: "calls"}); err == nil {
		t.Error("a link to itself must be refused")
	}
}

func TestParseGoMod(t *testing.T) {
	module, reqs := relations.ParseGoMod([]byte("module example.com/a\n\nrequire example.com/b v1.0.0\nrequire example.com/c v1.0.0 // indirect\n"))
	if module != "example.com/a" || !slices.Equal(reqs, []string{"example.com/b"}) {
		t.Errorf("got %q %v", module, reqs)
	}
	if module, reqs := relations.ParseGoMod(nil); module != "" || len(reqs) != 0 {
		t.Errorf("no go.mod: %q %v", module, reqs)
	}
}
