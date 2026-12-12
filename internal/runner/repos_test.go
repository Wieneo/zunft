package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A related repository's change travels (D92): the runner puts the neighbour on the run's
// branch, bundles what the agent committed there, and a later run, after the default branch
// moved, gets those commits back on the commit they started from.
func TestNeighboursTravel(t *testing.T) {
	// No background maintenance after a fetch: it would still write into a checkout the test
	// is done with.
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "gc.auto")
	t.Setenv("GIT_CONFIG_VALUE_0", "0")
	t.Setenv("GIT_CONFIG_KEY_1", "maintenance.auto")
	t.Setenv("GIT_CONFIG_VALUE_1", "false")
	r, z, dir, repo, b := setupRun(t)
	origin := t.TempDir()
	git(t, origin, "init", "-q", "-b", "main")
	git(t, origin, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "one")
	git(t, origin, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "two")
	// Each run has its own checkout of the neighbour, as in a fresh sandbox.
	clone := func(base string) string {
		nd := neighbourDir(base, "platform")
		git(t, "", "clone", "-q", "--depth", "1", "file://"+origin, nd)
		return nd
	}
	b.Reads, b.GitAuthorName, b.GitAuthorEmail = []string{"platform", "missing"}, "Zunft", "zunft@localhost"

	nd := clone(dir)
	r.prepareNeighbours(t.Context(), dir, b)
	if cur := git(t, nd, "symbolic-ref", "--short", "HEAD"); cur != b.Branch {
		t.Fatalf("the neighbour is on %s, want %s", cur, b.Branch)
	}
	base := git(t, nd, "rev-parse", "zunft-base")
	if err := os.WriteFile(filepath.Join(nd, "values.yaml"), []byte("secret: new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, nd, "add", "values.yaml")
	git(t, nd, "commit", "-q", "-m", "rename the secret")
	if err := os.WriteFile(filepath.Join(nd, "scratch.txt"), []byte("tried something\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.upload(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if z.bundle != nil || len(z.meta.Repos) != 1 {
		t.Fatalf("upload: own bundle %d bytes, repos %+v: want only the neighbour's", len(z.bundle), z.meta.Repos)
	}
	got := z.meta.Repos[0]
	head := git(t, nd, "rev-parse", b.Branch)
	if got.Repo != "platform" || got.Branch != b.Branch || got.BaseSHA != base || got.HeadSHA != head || len(z.repos["platform"]) == 0 {
		t.Errorf("the neighbour's change = %+v, %d bytes", got, len(z.repos["platform"]))
	}
	notes := strings.Join(z.notes, "\n")
	for _, want := range []string{"Committed the changes the agent left uncommitted in platform", "Packed 2 commit(s) in platform", "with changes in 1 related repository"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}

	// The next round: the default branch moved on meanwhile.
	git(t, origin, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "three")
	z.previous, z.heads = map[string][]byte{"platform": z.repos["platform"]}, map[string]string{"platform": head}
	b.Parts = []Part{{Repo: "platform", Branch: b.Branch, Base: base, Head: head}}
	next := t.TempDir()
	nd = clone(next)
	r.prepareNeighbours(t.Context(), next, b)
	if at := git(t, nd, "rev-parse", "HEAD"); at != head {
		t.Errorf("the neighbour is at %s, want the change's head %s", at, head)
	}
	if git(t, nd, "rev-parse", "zunft-base") != base {
		t.Error("zunft-base must be where the change started")
	}
	if _, err := os.Stat(filepath.Join(nd, "values.yaml")); err != nil {
		t.Error("the change's file is missing")
	}

	// QA reads the change on zunft-head.
	b.Branch = ""
	qa := t.TempDir()
	nd = clone(qa)
	r.prepareNeighbours(t.Context(), qa, b)
	if cur := git(t, nd, "symbolic-ref", "--short", "HEAD"); cur != "zunft-head" || git(t, nd, "rev-parse", "HEAD") != head {
		t.Errorf("QA's neighbour is on %s at %s", cur, git(t, nd, "rev-parse", "HEAD"))
	}
}
