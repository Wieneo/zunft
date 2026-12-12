package changeset_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zunft/internal/changeset"
	"zunft/internal/engineer"
	"zunft/internal/runs"
)

const branch = "zunft/1234abcd-add-median"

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

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture is a remote with one commit on main, and a clone where a run works on its branch.
type fixture struct {
	remote, work, base string
}

func newFixture(t *testing.T) fixture {
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	write(t, remote, "stats/stats.go", "package stats\n")
	git(t, remote, "add", "-A")
	git(t, remote, "commit", "-q", "-m", "first")
	work := filepath.Join(t.TempDir(), "work")
	git(t, "", "clone", "-q", remote, work)
	git(t, work, "checkout", "-q", "-b", branch)
	return fixture{remote: remote, work: work, base: git(t, work, "rev-parse", "HEAD")}
}

// commit adds files on the run's branch and returns the bundle and its change set.
func (f fixture) commit(t *testing.T, files map[string]string) (engineer.ChangeSet, []byte) {
	for name, content := range files {
		write(t, f.work, name, content)
	}
	git(t, f.work, "add", "-A")
	git(t, f.work, "commit", "-q", "-m", "change")
	return f.bundle(t, f.base+".."+branch)
}

func (f fixture) bundle(t *testing.T, revs ...string) (engineer.ChangeSet, []byte) {
	file := filepath.Join(t.TempDir(), "change.bundle")
	git(t, f.work, append([]string{"bundle", "create", "-q", file}, revs...)...)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return engineer.ChangeSet{Branch: branch, BaseSHA: f.base, HeadSHA: git(t, f.work, "rev-parse", branch)}, b
}

func check(t *testing.T, f fixture, cs engineer.ChangeSet, bundle []byte) (changeset.Result, map[string]engineer.Check) {
	t.Helper()
	c := &changeset.Checker{}
	res, err := c.Check(t.Context(), runs.Repo{Remote: f.remote, DefaultBranch: "main"}, cs, bundle)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]engineer.Check{}
	for _, ch := range res.Checks {
		byName[ch.Name] = ch
	}
	return res, byName
}

func TestGoodChange(t *testing.T) {
	f := newFixture(t)
	cs, b := f.commit(t, map[string]string{"stats/median.go": "package stats\n\nfunc Median() {}\n"})
	res, checks := check(t, f, cs, b)
	for _, ch := range res.Checks {
		if !ch.OK {
			t.Errorf("check %q failed: %s", ch.Name, ch.Detail)
		}
	}
	if len(checks) != 3 {
		t.Errorf("checks = %+v, want 3", res.Checks)
	}
	if len(res.Files) != 1 || res.Files[0].Path != "stats/median.go" || res.Files[0].Added != 3 {
		t.Errorf("files = %+v", res.Files)
	}
	if !strings.Contains(res.Diff, "+func Median() {}") {
		t.Errorf("diff = %q", res.Diff)
	}
}

// CI workflow files are code like any other: changing them isn't forbidden (D69).
func TestWorkflowChangeAllowed(t *testing.T) {
	f := newFixture(t)
	cs, b := f.commit(t, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	res, _ := check(t, f, cs, b)
	for _, c := range res.Checks {
		if !c.OK {
			t.Errorf("check %q failed: %s", c.Name, c.Detail)
		}
	}
}

func TestSecret(t *testing.T) {
	f := newFixture(t)
	// Assembled here, so the pattern never appears in this repository's own source. gitleaks
	// ignores placeholder-like values such as an alphabet run, so it looks random.
	token := "gh" + "p_" + "q8Xv2LmZ9rR4tYw7NpB3cF6hJ1sD5gA0eU2k"
	cs, b := f.commit(t, map[string]string{"deploy/config.go": "package deploy\n\nconst token = \"" + token + "\"\n"})
	_, checks := check(t, f, cs, b)
	c := checks["No secrets"]
	if c.OK || !strings.Contains(c.Detail, "deploy/config.go") {
		t.Errorf("secret check = %+v", c)
	}
	if strings.Contains(c.Detail, token) {
		t.Error("the detail must not repeat the secret")
	}
}

func TestWrongBase(t *testing.T) {
	f := newFixture(t)
	cs, b := f.commit(t, map[string]string{"stats/median.go": "package stats\n"})
	// The run claims to have started from a commit the remote doesn't have.
	git(t, f.work, "checkout", "-q", "--orphan", "elsewhere")
	write(t, f.work, "other.txt", "x\n")
	git(t, f.work, "add", "-A")
	git(t, f.work, "commit", "-q", "-m", "unrelated")
	cs.BaseSHA = git(t, f.work, "rev-parse", "HEAD")
	_, checks := check(t, f, cs, b)
	if c := checks["Starts from the run's commit"]; c.OK || !strings.Contains(c.Detail, "isn't in the repository") {
		t.Errorf("base check = %+v", c)
	}
}

func TestTwoBranches(t *testing.T) {
	f := newFixture(t)
	f.commit(t, map[string]string{"a.txt": "a\n"})
	git(t, f.work, "branch", "zunft/other")
	cs, b := f.bundle(t, f.base+".."+branch, "^"+f.base, "zunft/other")
	_, checks := check(t, f, cs, b)
	if c := checks["One zunft/ branch"]; c.OK {
		t.Errorf("branch check = %+v", c)
	}
}
