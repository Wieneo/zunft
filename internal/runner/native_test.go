package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A native OCR pass end to end: the runner writes ocr's config (provider = Zunft's proxy,
// API key = the run token), runs the ocr binary over the change, parses its findings and
// submits them to Zunft.
func TestOCRReviewSubmits(t *testing.T) {
	repo := t.TempDir()
	dir := t.TempDir()

	// A stub ocr: writes a canned report to the --output file, whatever the arguments were.
	stub := filepath.Join(t.TempDir(), "ocr")
	script := "#!/bin/sh\nout=\nprev=\nfor a in \"$@\"; do\n  [ \"$prev\" = \"--output\" ] && out=$a\n  prev=$a\ndone\ncat >\"$out\" <<'EOF'\n{\"status\":\"complete\",\"comments\":[{\"path\":\"a.go\",\"content\":\"nil dereference\",\"start_line\":4,\"severity\":\"high\"}],\"llm\":{\"model\":\"qwen3.5:4b\"},\"manifest\":{\"coverage\":{\"failed\":[]}}}\nEOF\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var submitted map[string]any
	var notes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/run/v1/submit-review":
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			if r.Header.Get("Authorization") != "Bearer zrt-secret" {
				t.Errorf("submit-review without the run token: %v", r.Header.Get("Authorization"))
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/run/v1/notes":
			var n struct{ Text string }
			_ = json.NewDecoder(r.Body).Decode(&n)
			mu.Lock()
			notes = append(notes, n.Text)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	r := &runner{env: Env{Token: "zrt-secret", URL: srv.URL, OCR: stub}, http: srv.Client(), log: slog.Default()}
	err := r.ocrReview(context.Background(), dir, repo, Briefing{
		Title: "Round amounts", Description: "Shows amounts in euros.", Base: "main", Head: "abc123", Model: "qwen3.5:4b",
	})
	if err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if submitted == nil {
		t.Fatal("no review was submitted")
	}
	if submitted["verdict"] != "comment" {
		t.Fatalf("verdict: %v", submitted["verdict"])
	}
	comments := submitted["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("comments: %v", comments)
	}
	c := comments[0].(map[string]any)
	if c["path"] != "a.go" || c["line"] != float64(4) || c["severity"] != "major" || c["body"] != "nil dereference" {
		t.Fatalf("comment: %+v", c)
	}

	// The provider config points at Zunft's proxy with the run's token, in the sandbox home.
	cfg, err := os.ReadFile(filepath.Join(dir, "home", ocrConfigDir, "config.json"))
	if err != nil || !strings.Contains(string(cfg), srv.URL+"/llm/v1") || !strings.Contains(string(cfg), "zunft") {
		t.Fatalf("ocr config: %s, %v", cfg, err)
	}
	tok, err := os.ReadFile(filepath.Join(dir, "home", ocrConfigDir, "api.key"))
	if err != nil || string(tok) != "zrt-secret" {
		t.Fatalf("api key file: %q, %v", tok, err)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "open-code-review used qwen3.5:4b; 1 findings") {
		t.Fatalf("notes: %q", joined)
	}
}

// A failed ocr run (non-zero exit, or an unreviewable status) fails the run for retry.
func TestOCRReviewFails(t *testing.T) {
	repo, dir := t.TempDir(), t.TempDir()
	stub := filepath.Join(t.TempDir(), "ocr")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	r := &runner{env: Env{Token: "t", URL: srv.URL, OCR: stub}, http: srv.Client(), log: slog.Default()}
	if err := r.ocrReview(context.Background(), dir, repo, Briefing{Title: "t", Base: "main", Head: "h"}); err == nil {
		t.Fatal("a failing ocr run must fail the run")
	}
}
