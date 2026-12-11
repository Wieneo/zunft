package runner

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// zunft is a fake of Zunft's runner API: it keeps notes and the uploaded change set.
type zunft struct {
	mu     sync.Mutex
	notes  []string
	meta   change
	bundle []byte
	// The other repositories' bundles uploaded, and the ones served as the previous change (D92).
	repos    map[string][]byte
	previous map[string][]byte
	heads    map[string]string
}

func (z *zunft) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	z.mu.Lock()
	defer z.mu.Unlock()
	switch r.URL.Path {
	case "/run/v1/notes":
		var n struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&n)
		z.notes = append(z.notes, n.Text)
		w.WriteHeader(http.StatusNoContent)
	case "/run/v1/change-set":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.Unmarshal([]byte(r.FormValue("meta")), &z.meta)
		if f, _, err := r.FormFile("bundle"); err == nil {
			z.bundle, _ = io.ReadAll(f)
		}
		z.repos = map[string][]byte{}
		for _, o := range z.meta.Repos {
			if f, _, err := r.FormFile("bundle:" + o.Repo); err == nil {
				z.repos[o.Repo], _ = io.ReadAll(f)
			}
		}
		_, _ = io.WriteString(w, "{}")
	case "/run/v1/previous-change":
		name := r.URL.Query().Get("repo")
		b, ok := z.previous[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Zunft-Head", z.heads[name])
		_, _ = w.Write(b)
	default:
		http.NotFound(w, r)
	}
}

func setupRun(t *testing.T) (*runner, *zunft, string, string, Briefing) {
	z := &zunft{}
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "config", "user.name", "Zunft")
	git(t, repo, "config", "user.email", "zunft@localhost")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	git(t, repo, "branch", "zunft-base")
	b := Briefing{Title: "Add Median", Branch: "zunft/1234abcd-add-median"}
	git(t, repo, "checkout", "-q", "-b", b.Branch)
	r := &runner{env: Env{Token: "zrt_x", URL: srv.URL, GitURL: srv.URL}, http: &http.Client{Timeout: 5 * time.Second}, log: slog.Default()}
	return r, z, dir, repo, b
}

// The agent committed one change and left another uncommitted, and ended on a branch of its
// own: everything goes on the run's branch, bundled.
func TestUploadPacksEverything(t *testing.T) {
	r, z, dir, repo, b := setupRun(t)
	if err := os.WriteFile(filepath.Join(repo, "median.go"), []byte("package stats\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "stats: add Median")
	git(t, repo, "checkout", "-q", "-b", "my-own-branch")
	if err := os.WriteFile(filepath.Join(repo, "median_test.go"), []byte("package stats\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := r.upload(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if z.meta.Branch != b.Branch || z.meta.BaseSHA != git(t, repo, "rev-parse", "zunft-base") || z.meta.HeadSHA != git(t, repo, "rev-parse", b.Branch) {
		t.Errorf("meta = %+v", z.meta)
	}
	if got := git(t, repo, "rev-list", "--count", "zunft-base.."+b.Branch); got != "2" {
		t.Errorf("%s commits on the branch, want 2", got)
	}
	// The uploaded bytes are a bundle of exactly the run's branch.
	file := filepath.Join(t.TempDir(), "up.bundle")
	if err := os.WriteFile(file, z.bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	if heads := git(t, repo, "bundle", "list-heads", file); heads != z.meta.HeadSHA+" refs/heads/"+b.Branch {
		t.Errorf("bundle heads = %q", heads)
	}
	notes := strings.Join(z.notes, "\n")
	for _, want := range []string{"left uncommitted", "Packed 2 commits", "Uploaded the change set"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
}

func TestUploadWithoutCommits(t *testing.T) {
	r, z, dir, repo, b := setupRun(t)
	if err := r.upload(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if z.bundle != nil || z.meta.Branch != b.Branch {
		t.Errorf("meta = %+v, bundle %d bytes: want no bundle", z.meta, len(z.bundle))
	}
	if !strings.Contains(strings.Join(z.notes, "\n"), "made no commits") {
		t.Errorf("notes = %v", z.notes)
	}
}
