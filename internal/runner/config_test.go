package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCrushConfigOutlastsTheModelGate(t *testing.T) {
	dir := t.TempDir()
	r := &runner{env: Env{URL: "http://zunft:8071", Token: "zr_x"}}
	if err := r.writeCrushConfig(dir, Briefing{Model: "qwen", ContextWindow: 32768, ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "config", "crush", "crush.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Options struct {
			RequestTimeout int `json:"request_timeout"`
		} `json:"options"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	// Crush's own default gives up after 5 minutes without a first token.
	if cfg.Options.RequestTimeout < 15*60 {
		t.Errorf("request_timeout = %ds, want at least 15 minutes", cfg.Options.RequestTimeout)
	}
}
