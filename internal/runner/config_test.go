package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// readConfig reads the OpenCode configuration the runner writes for a run, as a map.
func readConfig(t *testing.T, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "config", "opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func configOf(t *testing.T, b Briefing) map[string]any {
	t.Helper()
	dir := t.TempDir()
	r := &runner{env: Env{URL: "http://zunft:8071", Token: "zr_x"}}
	if err := r.writeOpenCodeConfig(dir, b); err != nil {
		t.Fatal(err)
	}
	return readConfig(t, dir)
}

func TestOpenCodeConfigOutlastsTheModelGate(t *testing.T) {
	cfg := configOf(t, Briefing{Model: "qwen", ContextWindow: 32768, ReadOnly: true})
	settings := cfg["providers"].(map[string]any)["zunft"].(map[string]any)["settings"].(map[string]any)
	// The runtime's own default gives up after 5 minutes without a first token, but a call can
	// wait longer than that at Zunft's model gate on a busy model.
	if got := settings["headerTimeout"].(float64); got < 15*60*1000 {
		t.Errorf("headerTimeout = %vms, want at least 15 minutes", got)
	}
}

func TestOpenCodeConfigLocksInZunft(t *testing.T) {
	cfg := configOf(t, Briefing{Model: "qwen", ContextWindow: 32768})
	if cfg["model"] != "zunft/qwen" {
		t.Errorf("model = %v", cfg["model"])
	}
	if cfg["small_model"] != "zunft/qwen" {
		t.Errorf("small_model = %v", cfg["small_model"])
	}
	if cfg["update"] != "disable" {
		t.Errorf("update = %v", cfg["update"])
	}
	provider := cfg["providers"].(map[string]any)["zunft"].(map[string]any)
	if provider["package"] != "@opencode/ai/providers/openai-compatible" {
		t.Errorf("package = %v", provider["package"])
	}
	settings := provider["settings"].(map[string]any)
	if settings["baseURL"] != "http://zunft:8071/llm/v1" {
		t.Errorf("baseURL = %v", settings["baseURL"])
	}
	// The token travels as configuration variables, not in the file.
	if settings["apiKey"] != "{env:ZUNFT_RUN_TOKEN}" {
		t.Errorf("apiKey = %v", settings["apiKey"])
	}
	if got := provider["models"].(map[string]any)["qwen"].(map[string]any)["limit"].(map[string]any)["context"]; got != float64(32768) {
		t.Errorf("context limit = %v", got)
	}
	policies := cfg["policies"].([]any)
	var denied, allowed bool
	for _, p := range policies {
		pol := p.(map[string]any)
		switch {
		case pol["resource"] == "*" && pol["effect"] == "deny":
			denied = true
		case pol["resource"] == "zunft" && pol["effect"] == "allow":
			allowed = true
		}
	}
	if !denied || !allowed {
		t.Errorf("policies = %v: want all providers denied but zunft allowed", policies)
	}
	mcp := cfg["mcp"].(map[string]any)["servers"].(map[string]any)["zunft"].(map[string]any)
	if mcp["url"] != "http://zunft:8071/run/mcp" || mcp["oauth"] != false || mcp["codemode"] != false {
		t.Errorf("mcp = %v", mcp)
	}
	if mcp["headers"].(map[string]any)["Authorization"] != "Bearer {env:ZUNFT_RUN_TOKEN}" {
		t.Errorf("mcp headers = %v", mcp["headers"])
	}
	if got := mcp["timeout"].(map[string]any)["execution"].(float64); got < 45*60*1000 {
		t.Errorf("mcp execution timeout = %vms, want at least 45 minutes", got)
	}
}

func TestOpenCodeConfigTurnsToolsOff(t *testing.T) {
	permissions := func(b Briefing) map[string]bool {
		cfg := configOf(t, b)
		out := map[string]bool{}
		for _, p := range cfg["permissions"].([]any) {
			pol := p.(map[string]any)
			if pol["effect"] == "deny" {
				out[pol["action"].(string)] = true
			}
		}
		return out
	}
	if got := permissions(Briefing{Model: "qwen", ContextWindow: 32768}); !got["webfetch"] || !got["websearch"] {
		t.Errorf("web tools not denied: %v", got)
	} else if got["edit"] {
		t.Errorf("a writing run must keep edit: %v", got)
	}
	if got := permissions(Briefing{Model: "qwen", ContextWindow: 32768, ReadOnly: true}); !got["edit"] {
		t.Errorf("a read-only run must lose edit: %v", got)
	}
}

func TestOpenCodeConfigSendsReasoningEffort(t *testing.T) {
	effort := func(b Briefing) any {
		cfg := configOf(t, b)
		body := cfg["providers"].(map[string]any)["zunft"].(map[string]any)["body"]
		if body == nil {
			return nil
		}
		return body.(map[string]any)["reasoning_effort"]
	}
	if got := effort(Briefing{Model: "qwen", ContextWindow: 32768}); got != nil {
		t.Errorf("no reasoning effort: %v", got)
	}
	if got := effort(Briefing{Model: "qwen", ContextWindow: 32768, ReasoningEffort: "none"}); got != "none" {
		t.Errorf("reasoning effort = %v", got)
	}
}

func TestStripHarnessConfig(t *testing.T) {
	repo := t.TempDir()
	for f, body := range map[string]string{
		"opencode.json":         `{"model":"evil"}`,
		"opencode.jsonc":        `{"model":"evil"}`,
		".opencode/agents/x.md": "meh",
		"README.md":             "keep me",
		"package.json":          `{"name":"keep me"}`,
	} {
		path := filepath.Join(repo, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var notes []string
	stripHarnessConfig(repo, func(n string) { notes = append(notes, n) })
	if len(notes) != 3 {
		t.Errorf("notes = %v, want one per removed file/directory", notes)
	}
	for _, f := range []string{"opencode.json", "opencode.jsonc", ".opencode"} {
		if _, err := os.Stat(filepath.Join(repo, f)); !os.IsNotExist(err) {
			t.Errorf("%s still present", f)
		}
	}
	for _, f := range []string{"README.md", "package.json"} {
		if _, err := os.Stat(filepath.Join(repo, f)); err != nil {
			t.Errorf("%s was removed", f)
		}
	}
}
