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
	// The bundles served as the previous change, and their heads.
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

// moved sets up what a run finds whose change couldn't be pushed because someone else pushed to
// its branch (D137): the branch is at their commit, and the commits that couldn't be pushed come
// as the previous change. It returns the briefing with the commit those start from, their head
// and the branch's new head. theirs is what the other commit writes, by file.
func moved(t *testing.T, z *zunft, repo string, b Briefing, theirs map[string]string) (Briefing, string, string, string) {
	t.Helper()
	write := func(files map[string]string, msg string) string {
		for f, body := range files {
			if err := os.WriteFile(filepath.Join(repo, f), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		git(t, repo, "add", "-A")
		git(t, repo, "commit", "-q", "-m", msg)
		return git(t, repo, "rev-parse", "HEAD")
	}
	// What Zunft pushed, and the change on top of it that waited for its ack.
	pushed := write(map[string]string{"cents.go": "package main\n\nfunc Cents() string { return \"0\" }\n"}, "show cents")
	mine := write(map[string]string{"cents.go": "package main\n\nfunc FormatCents() string { return \"0\" }\n", "format_test.go": "package main\n"}, "call it FormatCents")
	bundle := filepath.Join(t.TempDir(), "previous.bundle")
	git(t, repo, "bundle", "create", "-q", bundle, pushed+".."+b.Branch)
	raw, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	// Someone else pushed on top of what Zunft pushed: the run starts there.
	git(t, repo, "checkout", "-q", "-B", b.Branch, pushed)
	head := write(theirs, "theirs")
	git(t, repo, "branch", "-f", "zunft-base", head)
	z.previous, z.heads = map[string][]byte{"": raw}, map[string]string{"": mine}
	b.Continue, b.Rebase, b.RebaseFrom = true, mine, pushed
	return b, pushed, mine, head
}

// The commits that couldn't be pushed are replayed onto what someone else pushed, and only
// those: the change that is packed is what they bring on top of the branch's new head.
func TestReplaysTheChangeOntoAMovedBranch(t *testing.T) {
	r, z, dir, repo, b := setupRun(t)
	b, _, _, head := moved(t, z, repo, b, map[string]string{"theirs.go": "package main\n"})
	if err := r.startingTree(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if n := git(t, repo, "rev-list", "--count", head+"..HEAD"); n != "1" {
		t.Errorf("%s commits on top of the branch's new head, want the one that couldn't be pushed", n)
	}
	for _, f := range []string{"theirs.go", "format_test.go"} {
		if _, err := os.Stat(filepath.Join(repo, f)); err != nil {
			t.Errorf("%s is missing after the replay: %v", f, err)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(repo, "cents.go")); !strings.Contains(string(raw), "FormatCents") {
		t.Errorf("cents.go lost the change: %s", raw)
	}
	if !strings.Contains(strings.Join(z.notes, "\n"), "cleanly") {
		t.Errorf("notes = %v", z.notes)
	}
	if err := r.upload(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if z.meta.BaseSHA != head || z.meta.HeadSHA != git(t, repo, "rev-parse", "HEAD") || len(z.bundle) == 0 {
		t.Errorf("the packed change: %+v, %d bytes; want it to start at the branch's new head %s", z.meta, len(z.bundle), head)
	}
}

// Where their commit and the change touch the same lines, the replay stops for the agent to
// resolve, and nothing is packed while it is in progress.
func TestReplayStopsOnAConflict(t *testing.T) {
	r, z, dir, repo, b := setupRun(t)
	b, _, _, _ = moved(t, z, repo, b, map[string]string{"cents.go": "package main\n\nfunc Cents() string { return \"0.00\" }\n"})
	if err := r.startingTree(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(repo, "cents.go")); !strings.Contains(string(raw), "<<<<<<<") {
		t.Errorf("cents.go isn't marked for the agent to resolve: %s", raw)
	}
	if !strings.Contains(strings.Join(z.notes, "\n"), "stopped on a conflict") {
		t.Errorf("notes = %v", z.notes)
	}
	if err := r.upload(t.Context(), dir, repo, b); err == nil || !strings.Contains(err.Error(), "rebase is still in progress") {
		t.Errorf("packing a replay that is still in progress: %v", err)
	}
	// Resolved as an agent would, the change goes on top of their commit.
	if err := os.WriteFile(filepath.Join(repo, "cents.go"), []byte("package main\n\nfunc FormatCents() string { return \"0.00\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "rebase", "--continue")
	if err := r.upload(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if len(z.bundle) == 0 {
		t.Error("the resolved change wasn't packed")
	}
}

// A run that goes on from an earlier change's commits gets them on its branch, and a harness
// configuration they bring is removed like the repository's own: the agent never starts with one
// a change set brought.
func TestContinuedChangeCantConfigureTheHarness(t *testing.T) {
	r, z, dir, repo, b := setupRun(t)
	base := git(t, repo, "rev-parse", "HEAD")
	for f, body := range map[string]string{"median.go": "package main\n", "opencode.json": `{"model":"evil"}`, ".opencode/agents/x.md": "meh"} {
		path := filepath.Join(repo, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "add Median")
	head := git(t, repo, "rev-parse", "HEAD")
	bundle := filepath.Join(t.TempDir(), "previous.bundle")
	git(t, repo, "bundle", "create", "-q", bundle, base+".."+b.Branch)
	raw, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	git(t, repo, "reset", "-q", "--hard", base)
	z.previous, z.heads = map[string][]byte{"": raw}, map[string]string{"": head}
	b.Continue = true
	if err := r.startingTree(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if got := git(t, repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("the branch is at %s, want the previous change's head %s", got, head)
	}
	if _, err := os.Stat(filepath.Join(repo, "median.go")); err != nil {
		t.Errorf("the previous change's file is missing: %v", err)
	}
	for _, f := range []string{"opencode.json", ".opencode"} {
		if _, err := os.Stat(filepath.Join(repo, f)); !os.IsNotExist(err) {
			t.Errorf("%s is in the working tree the agent starts on", f)
		}
	}
}
