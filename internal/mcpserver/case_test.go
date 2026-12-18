package mcpserver_test

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/agents"
	"zunft/internal/cases"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/findings"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/outbox"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

// callErrorText returns the text content of a tool call's error result.
func callErrorText(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) string {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("%s with %v is not an error", tool, args)
	}
	raw, _ := json.Marshal(res.Content)
	return string(raw)
}

// People's harnesses and runs read a case by its id or the start of it: get_briefing can't take
// a case, get_case can.
func TestCaseOverMCP(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, err := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	cs := cases.New(pool, svc, outbox.New(pool, svc, noQueue{}, nil, slog.Default()), findings.New(pool), slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	srv := httptest.NewServer(mcpserver.Handler(c, mem, &mcpserver.Sources{Cases: cs}, "test", slog.Default()))
	t.Cleanup(srv.Close)
	_, secret, _ := c.CreateToken(t.Context(), lena, "OpenCode on my laptop", 24*time.Hour)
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
	if !slices.Contains(names, "get_case") {
		t.Errorf("tools = %v", names)
	}

	// The whole case's view, by its id and by its first 8 characters, as a case link carries it.
	for _, id := range []string{wi.CaseID.String(), wi.CaseID.String()[:8]} {
		out, isErr := call(t, s, "get_case", map[string]any{"case": id})
		got, _ := out["case"].(map[string]any)
		if isErr || got == nil {
			t.Fatalf("get_case %q = %v (error: %v)", id, out, isErr)
		}
		if got["id"] != wi.CaseID.String() || got["title"] != "Add Median" || got["status"] != "open" ||
			got["column"] != "implement" || len(got["tickets"].([]any)) != 1 {
			t.Errorf("get_case %q = %v", id, got)
		}
	}
	if _, isErr := call(t, s, "get_case", map[string]any{"case": strings.Repeat("f", 12)}); !isErr {
		t.Error("an unknown id must be an error")
	}
	if text := callErrorText(t, s, "get_case", map[string]any{"case": strings.Repeat("f", 12)}); !strings.Contains(text, "no such case") {
		t.Errorf("an unknown id's error = %q", text)
	}

	// A run of a case can read its case too: get_case is among its tools.
	_, token, err := svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	runSrv := httptest.NewServer(mcpserver.RunHandler(svc, mem, nil, &mcpserver.Sources{Cases: cs}, "test", slog.Default()))
	t.Cleanup(runSrv.Close)
	rs, err := connect(t, runSrv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rs.Close() })
	rtools, err := rs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names = nil
	for _, tool := range rtools.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Contains(names, "get_case") {
		t.Errorf("a run's tools = %v", names)
	}
	if out, isErr := call(t, rs, "get_case", map[string]any{"case": wi.CaseID.String()}); isErr || out["case"].(map[string]any)["id"] != wi.CaseID.String() {
		t.Errorf("a run reads its case = %v (error: %v)", out, isErr)
	}
}
