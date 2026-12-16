package runner

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// scriptedEndpoints answers OpenCode's model and MCP calls the way Zunft would, recording what
// OpenCode sends over the wire: the model, the tools (whose names tell Zunft's MCP naming and
// the read-only denies) and the conversation (so --continue must carry the earlier turns).
type scriptedEndpoints struct {
	mu       sync.Mutex
	requests []map[string]any
}

func (s *scriptedEndpoints) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/llm/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.requests = append(s.requests, body)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", sseDelta(map[string]any{"role": "assistant", "content": "Answer from probe."}))
		fmt.Fprintf(w, "data: %s\n\n", sseFinish())
		fmt.Fprintf(w, `data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`+"\n\n")
		fmt.Fprintf(w, "data: [DONE]\n\n")
	})
	mux.HandleFunc("/run/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			ID     any    `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-06-18",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "zunft", "version": "test"},
				}})
		case "notifications/initialized":
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0"})
		case "tools/list":
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []any{map[string]any{
					"name": "submit_result", "description": "Submit your result.",
					"inputSchema": map[string]any{"type": "object",
						"properties": map[string]any{"summary": map[string]any{"type": "string"}},
						"required":   []any{"summary"}},
				}}},
			})
		default:
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		}
	})
	return mux
}

func sseDelta(delta map[string]any) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta}}})
	return string(b)
}

func sseFinish() string {
	b, _ := json.Marshal(map[string]any{"choices": []any{
		map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}})
	return string(b)
}

// mainRequests are the recorded chats with tools: OpenCode's title and summary calls send none.
func (s *scriptedEndpoints) mainRequests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, rec := range s.requests {
		if tools, ok := rec["tools"].([]any); ok && len(tools) > 0 {
			out = append(out, rec)
		}
	}
	return out
}

func toolNames(rec map[string]any) []string {
	tools, _ := rec["tools"].([]any)
	var names []string
	for _, t := range tools {
		fn, _ := t.(map[string]any)["function"].(map[string]any)
		if name, ok := fn["name"].(string); ok {
			names = append(names, name)
		}
	}
	return names
}

func msgsOf(rec map[string]any) []string {
	messages, _ := rec["messages"].([]any)
	var out []string
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		role, _ := msg["role"].(string)
		content, _ := msg["content"].(string)
		out = append(out, role+":"+content)
	}
	return out
}

// TestOpenCodeLive lets the runner's OpenCode call actually run, against scripted model and MCP
// endpoints: `opencode run --auto` with the configuration the runner writes; a continued run
// shares the session; Zunft's MCP tools are named zunft_<tool>; read-only roles are not offered
// the file-editing tools. It skips unless ZUNFT_TEST_OPENCODE is set and opencode is on PATH.
func TestOpenCodeLive(t *testing.T) {
	if os.Getenv("ZUNFT_TEST_OPENCODE") == "" {
		t.Skip("set ZUNFT_TEST_OPENCODE=1 to run the runner against the real opencode binary")
	}
	if _, err := exec.LookPath("opencode"); err != nil {
		t.Skip("opencode is not on PATH")
	}
	se := &scriptedEndpoints{}
	srv := httptest.NewServer(se.handler())
	t.Cleanup(srv.Close)

	// A run's OpenCode must be its own: the runner's env inherits the sandbox's isolated HOME, so
	// the test does the same, or `opencode run` joins the user's own background service with its
	// real providers instead of a private one that reads the runner's configuration.
	t.Setenv("HOME", t.TempDir())

	// Each run's OpenCode starts a background service of its own (the HOME and XDG dirs are per
	// run); stop it when the test is done so no service lingers.
	stopService := func(dir string) {
		cmd := exec.Command("opencode", "service", "stop")
		cmd.Env = append(os.Environ(),
			"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
			"XDG_DATA_HOME="+filepath.Join(dir, "data"))
		_ = cmd.Run()
	}

	ctx := t.Context()
	dir := t.TempDir()
	t.Cleanup(func() { stopService(dir) })
	repo := t.TempDir()
	r := &runner{env: Env{URL: srv.URL, Token: "zrt_x", OpenCode: "opencode"},
		http: &http.Client{Timeout: 30 * time.Second}, log: slog.Default()}
	if err := r.writeOpenCodeConfig(dir, Briefing{Model: "probe", ContextWindow: 32768}); err != nil {
		t.Fatal(err)
	}

	answer, err := r.opencode(ctx, dir, repo, "Say hello", false)
	if err != nil {
		t.Fatalf("the first run: %v", err)
	}
	if answer != "Answer from probe." {
		t.Errorf("answer = %q", answer)
	}
	if _, err := r.opencode(ctx, dir, repo, "Say hello again", true); err != nil {
		t.Fatalf("the continued run: %v", err)
	}

	main := se.mainRequests()
	if len(main) < 2 {
		t.Fatalf("recorded %d main requests, want at least 2", len(main))
	}
	first := toolNames(main[0])
	if !contains(first, "zunft_submit_result") {
		t.Errorf("the first run's tools %v lack zunft_submit_result", first)
	}
	last := msgsOf(main[len(main)-1])
	if !contains(last, "assistant:Answer from probe.") {
		t.Errorf("the continued run didn't carry the earlier turns: %v", last)
	}

	// A read-only run must not be offered the file-editing tools.
	roDir := t.TempDir()
	t.Cleanup(func() { stopService(roDir) })
	roRepo := t.TempDir()
	ro := &runner{env: Env{URL: srv.URL, Token: "zrt_x", OpenCode: "opencode"},
		http: &http.Client{Timeout: 30 * time.Second}, log: slog.Default()}
	if err := ro.writeOpenCodeConfig(roDir, Briefing{Model: "probe", ContextWindow: 32768, ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	before := len(se.mainRequests())
	if _, err := ro.opencode(ctx, roDir, roRepo, "Read only review", false); err != nil {
		t.Fatalf("the read-only run: %v", err)
	}
	for _, rec := range se.mainRequests()[before:] {
		for _, name := range toolNames(rec) {
			if name == "edit" || name == "write" {
				t.Errorf("a read-only run was offered %s", name)
			}
		}
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
