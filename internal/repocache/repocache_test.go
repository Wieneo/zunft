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

// A change that was pushed as a branch is on main after a merge, however it was merged: as a
// merge commit or a fast-forward, where its commit is on main, and as a squash or a rebase,
// where only its changes are.
func TestLanded(t *testing.T) {
	// A repository with main, and a branch off it with two commits.
	start := func(t *testing.T) (dir, head string) {
		dir = t.TempDir()
		git(t, dir, "init", "-q", "-b", "main")
		commit(t, dir, "greeter.yaml", "image: greeter:1.0\nreplicas: 1\n")
		git(t, dir, "checkout", "-q", "-b", "zunft/fix")
		commit(t, dir, "greeter.yaml", "image: greeter:1.0\nreplicas: 1\nreadinessProbe: {}\n")
		head = commit(t, dir, "NOTES.md", "probes added\n")
		git(t, dir, "checkout", "-q", "main")
		return dir, head
	}
	landed := func(t *testing.T, dir, head string) bool {
		t.Helper()
		before := git(t, dir, "rev-parse", "main")
		got := repocache.Landed(t.Context(), dir, "main", head)
		if after := git(t, dir, "rev-parse", "main"); after != before {
			t.Fatalf("asking moved main from %s to %s", before, after)
		}
		return got
	}

	t.Run("not merged", func(t *testing.T) {
		dir, head := start(t)
		if landed(t, dir, head) {
			t.Error("a branch nobody merged counts as landed")
		}
		// Nor when main went on with something else meanwhile.
		commit(t, dir, "README.md", "hello\n")
		if landed(t, dir, head) {
			t.Error("unrelated work on main made the branch count as landed")
		}
	})
	t.Run("merge commit", func(t *testing.T) {
		dir, head := start(t)
		git(t, dir, "merge", "-q", "--no-ff", "-m", "merge", "zunft/fix")
		if !landed(t, dir, head) {
			t.Error("a merge commit isn't seen")
		}
	})
	t.Run("fast-forward", func(t *testing.T) {
		dir, head := start(t)
		git(t, dir, "merge", "-q", "--ff-only", "zunft/fix")
		if !landed(t, dir, head) {
			t.Error("a fast-forward isn't seen")
		}
	})
	t.Run("squash", func(t *testing.T) {
		dir, head := start(t)
		commit(t, dir, "README.md", "hello\n") // main went on before the merge
		git(t, dir, "merge", "-q", "--squash", "zunft/fix")
		git(t, dir, "commit", "-q", "-m", "fix (squashed)")
		if !landed(t, dir, head) {
			t.Error("a squash merge isn't seen")
		}
		// The branch is deleted afterwards, as GitLab and GitHub offer: the commit is still known.
		git(t, dir, "branch", "-q", "-D", "zunft/fix")
		if !landed(t, dir, head) {
			t.Error("a squash merge isn't seen once the branch is deleted")
		}
	})
	t.Run("rebase", func(t *testing.T) {
		dir, head := start(t)
		commit(t, dir, "README.md", "hello\n")
		git(t, dir, "cherry-pick", "main..zunft/fix") // what a rebase merge leaves on main: new commits
		if !landed(t, dir, head) {
			t.Error("a rebase merge isn't seen")
		}
	})
	t.Run("reverted", func(t *testing.T) {
		dir, head := start(t)
		git(t, dir, "merge", "-q", "--squash", "zunft/fix")
		git(t, dir, "commit", "-q", "-m", "fix (squashed)")
		git(t, dir, "revert", "--no-edit", "HEAD")
		if landed(t, dir, head) {
			t.Error("a change reverted on main counts as landed")
		}
	})
	t.Run("the same lines changed again", func(t *testing.T) {
		dir, head := start(t)
		git(t, dir, "merge", "-q", "--squash", "zunft/fix")
		git(t, dir, "commit", "-q", "-m", "fix (squashed)")
		commit(t, dir, "greeter.yaml", "image: greeter:1.0\nreplicas: 1\nreadinessProbe: {httpGet: {path: /ready}}\n")
		if landed(t, dir, head) {
			t.Error("it can't tell here, and must say no rather than guess")
		}
	})
	t.Run("a commit the clone doesn't have", func(t *testing.T) {
		dir, _ := start(t)
		if landed(t, dir, strings.Repeat("ab", 20)) {
			t.Error("an unknown commit counts as landed")
		}
	})
}

// TestConflictFiles asks a cache about how a branch's head merges into main (D133).
func TestConflictFiles(t *testing.T) {
	// A branch that would conflict with a change on main, a clean one, and a base that neither
	// changes: the merge-tree answers only from the commits, so the cache's own clone is enough.
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	git(t, remote, "config", "user.email", "t@example.com")
	git(t, remote, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(remote, "a.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "add", "-A")
	git(t, remote, "commit", "-q", "-m", "base")
	base := git(t, remote, "rev-parse", "HEAD")
	git(t, remote, "checkout", "-qb", "zunft/fix")
	if err := os.WriteFile(filepath.Join(remote, "a.txt"), []byte("line1\nF2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "commit", "-qam", "zunft's fix")
	feat := git(t, remote, "rev-parse", "HEAD")
	git(t, remote, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(remote, "a.txt"), []byte("line1\nM2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "commit", "-qam", "main's move")
	git(t, remote, "checkout", "-qb", "zunft/clean")
	commit(t, remote, "b.txt", "new\n")
	clean := git(t, remote, "rev-parse", "HEAD")
	git(t, remote, "checkout", "-q", "main")

	c := repocache.New(t.TempDir(), nil, time.Hour)
	r := repocache.Repo{ID: uuid.New(), Remote: remote, DefaultBranch: "main"}
	if _, err := c.Sync(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	files, found, err := repocache.ConflictFiles(t.Context(), c.Path(r.ID), "main", feat)
	if err != nil || !found || strings.Join(files, " ") != "a.txt" {
		t.Fatalf("the conflicting branch: %v, %v, %v; want a.txt", files, found, err)
	}
	files, found, err = repocache.ConflictFiles(t.Context(), c.Path(r.ID), "main", clean)
	if err != nil || !found || len(files) != 0 {
		t.Fatalf("the clean branch: %v, %v, %v; want none", files, found, err)
	}
	files, found, err = repocache.ConflictFiles(t.Context(), c.Path(r.ID), "main", base)
	if err != nil || !found || len(files) != 0 {
		t.Fatalf("the base: %v, %v, %v; want none", files, found, err)
	}
	if _, found, err := repocache.ConflictFiles(t.Context(), c.Path(r.ID), "main", strings.Repeat("ab", 20)); err != nil || found {
		t.Fatalf("a commit the clone hasn't got: %v, %v", found, err)
	}
}
