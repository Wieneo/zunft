package repocache_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/repocache"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=T"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, file, content string) string {
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "change "+file)
	return git(t, dir, "rev-parse", "HEAD")
}

func TestSyncAndRead(t *testing.T) {
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	first := commit(t, remote, "README.md", "hello\n")
	c := repocache.New(t.TempDir(), nil, time.Hour)
	r := repocache.Repo{ID: uuid.New(), Remote: remote, DefaultBranch: "main"}

	head, err := c.Sync(t.Context(), r)
	if err != nil || head != first {
		t.Fatalf("first sync: %s, %v; want %s", head, err, first)
	}
	// New commits and branches arrive with the next sync.
	second := commit(t, remote, "go.mod", "module example.com/x\n")
	git(t, remote, "branch", "feature")
	head, err = c.Sync(t.Context(), r)
	if err != nil || head != second {
		t.Fatalf("second sync: %s, %v; want %s", head, err, second)
	}
	if got := git(t, c.Path(r.ID), "rev-parse", "feature"); got != second {
		t.Errorf("branch feature = %s", got)
	}

	files, err := repocache.Files(t.Context(), c.Path(r.ID), "main")
	if err != nil || strings.Join(files, " ") != "README.md go.mod" {
		t.Errorf("Files = %v, %v", files, err)
	}
	b, err := repocache.ReadFile(t.Context(), c.Path(r.ID), "main", "go.mod", 1<<20)
	if err != nil || string(b) != "module example.com/x\n" {
		t.Errorf("ReadFile = %q, %v", b, err)
	}
}

// Work in a temporary clone adds nothing to the cache.
func TestCloneSharesButIsolates(t *testing.T) {
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	commit(t, remote, "a.txt", "a\n")
	c := repocache.New(t.TempDir(), nil, time.Hour)
	r := repocache.Repo{ID: uuid.New(), Remote: remote, DefaultBranch: "main"}

	dir, cleanup, err := c.Clone(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if url := git(t, dir, "remote", "get-url", "origin"); url != remote {
		t.Errorf("the clone's origin is %s, want the remote", url)
	}
	git(t, dir, "update-ref", "refs/zunft/check", "main")
	if out, err := exec.Command("git", "-C", c.Path(r.ID), "rev-parse", "--verify", "--quiet", "refs/zunft/check").Output(); err == nil {
		t.Errorf("a ref made in the clone appeared in the cache: %s", out)
	}
}

func TestSyncFailure(t *testing.T) {
	c := repocache.New(t.TempDir(), nil, time.Hour)
	r := repocache.Repo{ID: uuid.New(), Remote: filepath.Join(t.TempDir(), "missing"), DefaultBranch: "main"}
	if _, err := c.Sync(t.Context(), r); err == nil {
		t.Error("a missing remote must fail")
	}
	if _, err := os.Stat(c.Path(r.ID)); !os.IsNotExist(err) {
		t.Error("a failed first clone must leave nothing behind")
	}
}
