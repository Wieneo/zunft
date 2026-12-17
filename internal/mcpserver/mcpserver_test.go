package mcpserver_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/core"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/testdb"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url, token string) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "opencode", Version: "test"}, nil)
	return client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: url, HTTPClient: &http.Client{Transport: bearer{token}}, MaxRetries: -1,
	}, nil)
}

func call(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if res.StructuredContent != nil {
		raw, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(raw, &out)
	}
	return out, res.IsError
}

func TestMemoryOverMCP(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	srv := httptest.NewServer(mcpserver.Handler(c, mem, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)

	lena, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := c.CreateToken(t.Context(), lena, "OpenCode on my laptop", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := connect(t, srv.URL, "zft_wrong"); err == nil {
		t.Fatal("an unknown token must be refused")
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
	slices.Sort(names)
	if !slices.Equal(names, []string{"get_memory", "propose_memory", "search_memory"}) {
		t.Errorf("tools = %v", names)
	}

	out, isErr := call(t, s, "propose_memory", map[string]any{"text": "Table-driven tests with lower-case t.Run names"})
	if isErr || out["note"] != "Stored in personal memory." {
		t.Fatalf("propose personal: %v (error: %v)", out, isErr)
	}
	out, isErr = call(t, s, "propose_memory", map[string]any{"text": "Retries must respect the delivery deadline", "scope": "repo"})
	if !isErr {
		t.Errorf("scope repo without a repo must fail, got %v", out)
	}
	if _, isErr = call(t, s, "propose_memory", map[string]any{"text": "Retries must respect the delivery deadline", "scope": "repo", "repo": "billing-api"}); isErr {
		t.Error("a shared proposal should work")
	}

	out, isErr = call(t, s, "search_memory", map[string]any{"query": "tests"})
	entries, _ := out["entries"].([]any)
	if isErr || len(entries) != 1 {
		t.Fatalf("search should find the personal entry only (the shared one waits for review): %v", out)
	}
	id := entries[0].(map[string]any)["id"].(string)
	out, isErr = call(t, s, "get_memory", map[string]any{"id": id})
	if isErr || out["proposedBy"] != "Lena Hoffmann" || out["source"] != "MCP (opencode)" {
		t.Errorf("get_memory = %v", out)
	}

	review, err := mem.List(t.Context(), lena, memory.ViewReview, 10)
	if err != nil || len(review) != 1 || review[0].ScopeRef != "billing-api" {
		t.Errorf("review queue = %+v, %v", review, err)
	}
}

func TestRevokedTokenIsRefused(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	srv := httptest.NewServer(mcpserver.Handler(c, mem, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)

	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "jonas", DisplayName: "Jonas Weber"})
	if err != nil {
		t.Fatal(err)
	}
	tok, secret, err := c.CreateToken(t.Context(), u, "OpenCode", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RevokeToken(t.Context(), u, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := connect(t, srv.URL, secret); err == nil {
		t.Error("a revoked token must be refused")
	}
	if list, _ := c.ListTokens(t.Context(), u); len(list) != 0 {
		t.Errorf("revoked tokens are not listed, got %d", len(list))
	}
}
