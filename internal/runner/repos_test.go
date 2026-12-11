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
	r, z, dir, repo, b := setupRun(t)
	origin := t.TempDir()
	git(t, origin, "init", "-q", "-b", "main")
	git(t, origin, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "one")
	git(t, origin, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "two")
	clone := func() string {
		nd := neighbourDir(dir, "platform")
		_ = os.RemoveAll(nd)
		git(t, "", "clone", "-q", "--depth", "1", "file://"+origin, nd)
		return nd
	}
	b.Reads, b.GitAuthorName, b.GitAuthorEmail = []string{"platform", "missing"}, "Zunft", "zunft@localhost"

	nd := clone()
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
	for _, want := range []string{"Packed 1 commit(s) in platform", "platform has uncommitted edits", "with changes in 1 related repository"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}

	// The next round: the default branch moved on meanwhile.
	git(t, origin, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "--allow-empty", "-m", "three")
	z.previous, z.heads = map[string][]byte{"platform": z.repos["platform"]}, map[string]string{"platform": head}
	b.Parts = []Part{{Repo: "platform", Branch: b.Branch, Base: base, Head: head}}
	nd = clone()
	r.prepareNeighbours(t.Context(), dir, b)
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
	nd = clone()
	r.prepareNeighbours(t.Context(), dir, b)
	if cur := git(t, nd, "symbolic-ref", "--short", "HEAD"); cur != "zunft-head" || git(t, nd, "rev-parse", "HEAD") != head {
		t.Errorf("QA's neighbour is on %s at %s", cur, git(t, nd, "rev-parse", "HEAD"))
	}
}
