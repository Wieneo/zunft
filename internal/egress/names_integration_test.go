package egress_test

import (
	"log/slog"
	"strings"
	"testing"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/egress"
	"zunft/internal/testdb"
)

func TestNames(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann", Email: "lena@corp.example"})
	if err != nil {
		t.Fatal(err)
	}
	q := dbq.New(pool)
	for _, r := range []dbq.InsertRepoParams{
		{Name: "billing-api", Remote: "https://github.com/acme-internal/billing-api", DefaultBranch: "main"},
		{Name: "infra/api", Remote: "https://git.corp.example/infra/api", DefaultBranch: "main"},
	} {
		if _, err := q.InsertRepo(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	// The catalog: a service with an image on our registry, one on a public registry.
	if _, err := pool.Exec(t.Context(), `
		WITH s AS (INSERT INTO services (name) VALUES ('ledger-service') RETURNING id)
		INSERT INTO service_facts (service_id, kind, value, origin, status)
		SELECT id, 'image', v, 'rule', 'active' FROM s, unnest(ARRAY['registry.corp.example:5000/payments/ledger-service', 'ghcr.io/acme-tools/ledger-service', 'nginx']) AS v`); err != nil {
		t.Fatal(err)
	}
	// A Jira project: its server, name and components, and its issue keys.
	if _, err := pool.Exec(t.Context(), `INSERT INTO jira_projects (url, project_key, name, components, token)
		VALUES ('https://jira.corp.example', 'PAY', 'Payments Platform', ARRAY['Settlement', 'UI'], '\x00')`); err != nil {
		t.Fatal(err)
	}
	s := egress.NewStore(pool)
	falcon, err := s.Add(t.Context(), lena, "Project Falcon")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(t.Context(), lena, "project falcon"); err == nil {
		t.Error("a name that's on the list already must be refused")
	}
	terms, err := s.Terms(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, term := range terms {
		got[term.Text] = term.Source
	}
	for text, source := range map[string]string{
		"Project Falcon": "manual", "billing-api": "repository", "acme-internal": "repository", "infra/api": "repository",
		"infra": "repository", "git.corp.example": "git host", "Lena Hoffmann": "person", "Hoffmann": "person", "corp.example": "email domain",
		"ledger-service": "service", "registry.corp.example": "image registry", "acme-tools": "image registry",
		"jira.corp.example": "jira", "Payments Platform": "jira", "Settlement": "jira", "PAY": "issue key",
	} {
		if got[text] != source {
			t.Errorf("%s: source %q, want %q", text, got[text], source)
		}
	}
	if _, ok := got["UI"]; ok {
		t.Error("a component under four characters is too generic to keep")
	}
	if term, ok := egress.Match(terms, "rollback of PAY-412"); !ok || term.Source != "issue key" {
		t.Errorf("an issue key: %+v, %v", term, ok)
	}
	if _, ok := got["ghcr.io"]; ok {
		t.Error("a public registry is not an internal name")
	}
	if _, ok := got["api"]; ok {
		t.Error("derived names under four characters are too generic to keep")
	}
	if _, ok := egress.Match(terms, "falcon project timeline"); ok {
		t.Error("the words in another order are not the name")
	}
	if term, ok := egress.Match(terms, "PROJECT-FALCON rollout"); !ok || term.Text != "Project Falcon" {
		t.Errorf("Match = %+v, %v", term, ok)
	}

	if err := s.Delete(t.Context(), lena, *falcon.ID); err != nil {
		t.Fatal(err)
	}
	terms, _ = s.Terms(t.Context())
	for _, term := range terms {
		if strings.EqualFold(term.Text, "Project Falcon") {
			t.Error("a removed name must be gone at once, not after the cache expires")
		}
	}

	// Kinds (D79): Zunft finds billing-api and Payments Platform ordinary, infra/api's host and
	// the people distinctive; an engineer can choose otherwise, and give the choice back.
	kind := func(text string) egress.Term {
		t.Helper()
		all, err := s.Terms(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, term := range all {
			if term.Text == text {
				return term
			}
		}
		t.Fatalf("no term %q", text)
		return egress.Term{}
	}
	if _, err := s.Add(t.Context(), lena, "Project Atlas"); err != nil {
		t.Fatal(err)
	}
	if b := kind("billing-api"); !b.Ordinary || b.Chosen || b.Fixed {
		t.Errorf("billing-api: %+v", b)
	}
	if p := kind("Payments Platform"); !p.Ordinary {
		t.Errorf("Payments Platform: %+v", p)
	}
	if h := kind("git.corp.example"); h.Ordinary || !h.Fixed {
		t.Errorf("a host: %+v", h)
	}
	if f := kind("Project Atlas"); f.Ordinary {
		t.Errorf("a name added by hand is distinctive unless chosen otherwise: %+v", f)
	}
	no, yes := false, true
	if b, err := s.SetKind(t.Context(), lena, "Billing API", &no); err != nil || b.Ordinary || !b.Chosen || b.Text != "billing-api" {
		t.Errorf("choose distinctive: %+v, %v", b, err)
	}
	if _, ok := egress.Match(mustTerms(t, s), "billing api retries"); !ok {
		t.Error("a name chosen distinctive is refused as plain words too")
	}
	if f, err := s.SetKind(t.Context(), lena, "project atlas", &yes); err != nil || !f.Ordinary || !f.Chosen {
		t.Errorf("choose ordinary: %+v, %v", f, err)
	}
	if b, err := s.SetKind(t.Context(), lena, "billing-api", nil); err != nil || !b.Ordinary || b.Chosen {
		t.Errorf("give the choice back: %+v, %v", b, err)
	}
	if _, err := s.SetKind(t.Context(), lena, "Hoffmann", &yes); err == nil {
		t.Error("a person's name stays distinctive")
	}
	if _, err := s.SetKind(t.Context(), lena, "no such name", &yes); err == nil {
		t.Error("an unknown name must be refused")
	}
}

func mustTerms(t *testing.T, s *egress.Store) []egress.Term {
	t.Helper()
	terms, err := s.Terms(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return terms
}
