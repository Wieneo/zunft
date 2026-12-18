package runner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Related repositories are for reading (D112): what the agent changes in one stays behind, and
// the runner tells Zunft which ones it changed, by a commit or by files left changed.
func TestChangedNeighboursAreNamed(t *testing.T) {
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
	b.Reads = []ReadRef{{Name: "platform"}, {Name: "gateway"}, {Name: "docs"}, {Name: "missing"}}
	dirs := map[string]string{}
	for _, read := range b.Reads[:3] {
		name := read.Name
		dirs[name] = neighbourDir(dir, name)
		git(t, "", "clone", "-q", "--depth", "1", "file://"+origin, dirs[name])
	}
	r.markNeighbours(t.Context(), dir, b)
	if got := r.changedNeighbours(t.Context(), dir, b); len(got) != 0 {
		t.Fatalf("before the agent: %v", got)
	}

	// The agent commits in platform and leaves a file in docs; gateway it only reads.
	if err := os.WriteFile(filepath.Join(dirs["platform"], "values.yaml"), []byte("secret: new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dirs["platform"], "add", "values.yaml")
	git(t, dirs["platform"], "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-q", "-m", "rename the secret")
	if err := os.WriteFile(filepath.Join(dirs["docs"], "scratch.txt"), []byte("tried something\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.upload(t.Context(), dir, repo, b); err != nil {
		t.Fatal(err)
	}
	if z.bundle != nil || !slices.Equal(z.meta.Elsewhere, []string{"platform", "docs"}) {
		t.Errorf("upload: own bundle %d bytes, elsewhere %v; want no bundle, and platform and docs named", len(z.bundle), z.meta.Elsewhere)
	}
}
