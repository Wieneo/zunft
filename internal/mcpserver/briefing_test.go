package mcpserver_test

import (
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/briefing"
	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/findings"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

// Engineers' tools get the same start agents get: get_briefing and get_service.
func TestBriefingOverMCP(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "none", AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	repo, err := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "billing-api", Remote: "https://example.com/billing-api.git"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Runs.StoreDocs(t.Context(), repo.ID, "abc", []runs.Doc{{Path: "AGENTS.md", Content: "Money is int64 cents."}}); err != nil {
		t.Fatal(err)
	}
	cat := catalog.New(pool)
	if _, _, err := cat.Apply(t.Context(), repo.ID, "abc", []catalog.Found{{Service: "billing-api", Kind: "repo", Value: "billing-api", Rule: "found-in-repo"}}); err != nil {
		t.Fatal(err)
	}
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	b := &briefing.Builder{Runs: svc.Runs, Indexer: svc.Indexer, Engineer: svc.Engineer, Catalog: cat, Findings: findings.New(pool), Memory: mem}
	srv := httptest.NewServer(mcpserver.Handler(c, mem, &mcpserver.Sources{Catalog: cat, Briefings: b}, "test", slog.Default()))
	t.Cleanup(srv.Close)
	_, secret, err := c.CreateToken(t.Context(), lena, "OpenCode on my laptop", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s, err := connect(t, srv.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	tools, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Contains(names, "get_briefing") || !slices.Contains(names, "get_service") {
		t.Errorf("tools = %v", names)
	}
	out, isErr := call(t, s, "get_briefing", map[string]any{"repo": "billing-api"})
	text, _ := out["briefing"].(string)
	if isErr || !strings.Contains(text, "Money is int64 cents.") || !strings.Contains(text, "- billing-api; repositories billing-api") {
		t.Errorf("get_briefing = %v (error: %v)", out, isErr)
	}
	if _, isErr := call(t, s, "get_briefing", map[string]any{}); !isErr {
		t.Error("a briefing about nothing must be an error")
	}
}
