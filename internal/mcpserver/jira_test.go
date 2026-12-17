package mcpserver_test

import (
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/jira"
	"zunft/internal/jira/jiratest"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/secretbox"
	"zunft/internal/testdb"
)

// Laptop tools and runs find Jira issues and read them.
func TestJiraOverMCP(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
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
	srv := httptest.NewServer(mcpserver.Handler(c, mem, &mcpserver.Sources{Jira: js}, "test", slog.Default()))
	t.Cleanup(srv.Close)
	_, secret, _ := c.CreateToken(ctx, lena, "OpenCode", 24*time.Hour)
	s, err := connect(t, srv.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	out, isErr := call(t, s, "search_jira", map[string]any{"query": "invoice rounding VAT"})
	issues, _ := out["issues"].([]any)
	if isErr || len(issues) == 0 || issues[0].(map[string]any)["key"] != "PAY-104" {
		t.Errorf("search_jira = %v (error: %v)", out, isErr)
	}
	out, isErr = call(t, s, "get_jira_issue", map[string]any{"key": "PAY-104"})
	text, _ := out["issue"].(string)
	if isErr || !strings.Contains(text, "rounding per line") || !strings.HasSuffix(out["url"].(string), "/browse/PAY-104") {
		t.Errorf("get_jira_issue = %v (error: %v)", out, isErr)
	}
	if out, isErr := call(t, s, "get_jira_issue", map[string]any{"key": "PAY-999"}); isErr || !strings.Contains(out["note"].(string), "search_jira") {
		t.Errorf("an unknown key = %v (error: %v)", out, isErr)
	}
	if _, isErr := call(t, s, "search_jira", map[string]any{"query": " "}); !isErr {
		t.Error("a search for nothing must be an error")
	}
}
