package runner

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fetch sandbox writes the request's files, runs the command without Zunft's own variables,
// and sends back its exit code, its output and what it wrote.
func TestFetch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZUNFT_SOMETHING", "not for the command")
	var meta struct {
		ExitCode int    `json:"exitCode"`
		Output   string `json:"output"`
	}
	var result []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer zft_secret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/fetch/v1/request":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"command": `cat go.mod; echo "zunft=[$ZUNFT_SOMETHING] proxy=[$HTTPS_PROXY]"; mkdir -p vendor/x && echo dep > vendor/x/x.go; echo cached > "$HOME/.cache-x"; exit 3`,
				"files":   []map[string]string{{"path": "go.mod", "content": "module demo\n"}},
				"env":     []string{"HTTPS_PROXY=http://egress:3128"},
			})
		case "/fetch/v1/result":
			mr, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(part)
				switch part.FormName() {
				case "meta":
					_ = json.Unmarshal(b, &meta)
				case "result":
					result = b
				}
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	if err := Fetch(t.Context(), FetchEnv{Token: "zft_secret", URL: srv.URL}, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if meta.ExitCode != 3 {
		t.Errorf("exit code %d", meta.ExitCode)
	}
	if !strings.Contains(meta.Output, "module demo") || !strings.Contains(meta.Output, "zunft=[] proxy=[http://egress:3128]") {
		t.Errorf("output: %q", meta.Output)
	}
	names := entryNames(t, result)
	for _, want := range []string{"repo/vendor/x/x.go", "home/.cache-x"} {
		if !names[want] {
			t.Errorf("%s isn't in the result: %v", want, names)
		}
	}
	if names["repo/go.mod"] {
		t.Error("the request's own file came back unchanged")
	}
	if _, err := os.Stat(filepath.Join(home, "work", "repo", "go.mod")); err != nil {
		t.Errorf("the files go where a run has its checkout: %v", err)
	}
}
