package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zunft/internal/dependencies"
)

// A request's files against the base commit: unchanged, changed with a diff, or new.
func TestCompareFiles(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "T")
	for p, c := range map[string]string{"go.mod": "module demo\n\ngo 1.27\n", "go.sum": "a v1 h1:x=\n"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	sha := git("rev-parse", "HEAD")

	changes, err := compareFiles(t.Context(), dir, sha, []dependencies.DependencyFile{
		{Path: "go.mod", Content: "module demo\n\ngo 1.27\n\nrequire helm.sh/helm/v3 v3.17.0\n"},
		{Path: "go.sum", Content: "a v1 h1:x=\n"},
		{Path: "tools/go.mod", Content: "module tools\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]dependencies.FileChange{}
	for _, c := range changes {
		got[c.Path] = c
	}
	if c := got["go.mod"]; c.Change != "changed" || !strings.Contains(c.Diff, "+require helm.sh/helm/v3 v3.17.0") || !strings.HasPrefix(c.Diff, "@@") {
		t.Errorf("go.mod: %+v", c)
	}
	if c := got["go.sum"]; c.Change != "unchanged" || c.Diff != "" {
		t.Errorf("go.sum: %+v", c)
	}
	if c := got["tools/go.mod"]; c.Change != "new" || !strings.Contains(c.Diff, "+module tools") {
		t.Errorf("tools/go.mod: %+v", c)
	}
}
