package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What a fetch's command writes travels into the run: new and changed files in the checkout and
// the home directory, links, and modes. What it didn't touch stays behind, and so does the
// run's own directory.
func TestChangesTravel(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "work", "repo")
	write(t, filepath.Join(repo, "go.mod"), "module demo\n")
	write(t, filepath.Join(repo, "untouched.txt"), "same\n")
	write(t, filepath.Join(home, ".profile"), "# as the image has it\n")
	before, err := snapshot(home)
	if err != nil {
		t.Fatal(err)
	}

	// The command: a lock file rewritten, a module cache with a read-only directory, a project
	// directory with a link, and a stray file in the run's own directory.
	write(t, filepath.Join(repo, "go.mod"), "module demo\n\nrequire example.com/x v1.0.0\n")
	write(t, filepath.Join(repo, "node_modules", "x", "index.js"), "module.exports = 1\n")
	if err := os.Symlink("x/index.js", filepath.Join(repo, "node_modules", "x.js")); err != nil {
		t.Fatal(err)
	}
	mod := filepath.Join(home, "go", "pkg", "mod", "example.com", "x@v1.0.0")
	write(t, filepath.Join(mod, "x.go"), "package x\n")
	if err := os.Chmod(filepath.Join(mod, "x.go"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(mod, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mod, 0o755) })
	write(t, filepath.Join(home, "work", "stray.txt"), "not the command's to send\n")

	var buf bytes.Buffer
	if _, err := writeChanges(&buf, home, repo, withRunDir(before, home, filepath.Join(home, "work"), repo)); err != nil {
		t.Fatal(err)
	}
	names := entryNames(t, buf.Bytes())
	for _, want := range []string{"repo/go.mod", "repo/node_modules/x/index.js", "repo/node_modules/x.js", "home/go/pkg/mod/example.com/x@v1.0.0/x.go"} {
		if !names[want] {
			t.Errorf("%s doesn't travel: %v", want, names)
		}
	}
	for _, stay := range []string{"repo/untouched.txt", "home/.profile", "home/work/stray.txt", "home/work/"} {
		if names[stay] {
			t.Errorf("%s travels: %v", stay, names)
		}
	}

	// The run: its checkout and home directory elsewhere, a module cache directory already there
	// and read-only, as Go leaves it.
	runHome := t.TempDir()
	runDir := filepath.Join(runHome, "run")
	runRepo := filepath.Join(runDir, "repo")
	write(t, filepath.Join(runRepo, "go.mod"), "module demo\n")
	write(t, filepath.Join(runDir, "config", "opencode", "opencode.json"), "{}")
	u, err := unpack(bytes.NewReader(buf.Bytes()), runHome, runRepo, []string{runDir})
	if err != nil {
		t.Fatal(err)
	}
	n := u.entries
	if !slices.Contains(u.repoFiles, "node_modules/x/index.js") || !slices.Contains(u.repoFiles, "go.mod") || slices.Contains(u.repoFiles, "go/pkg/mod/example.com/x@v1.0.0/x.go") {
		t.Errorf("the checkout's files: %v", u.repoFiles)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(runHome, "go", "pkg", "mod", "example.com", "x@v1.0.0"), 0o755) })
	if n == 0 {
		t.Fatal("nothing unpacked")
	}
	if got := read(t, filepath.Join(runRepo, "go.mod")); !strings.Contains(got, "require example.com/x") {
		t.Errorf("go.mod: %q", got)
	}
	if got := read(t, filepath.Join(runRepo, "node_modules", "x.js")); got != "module.exports = 1\n" {
		t.Errorf("through the link: %q", got)
	}
	runMod := filepath.Join(runHome, "go", "pkg", "mod", "example.com", "x@v1.0.0")
	if fi, err := os.Stat(filepath.Join(runMod, "x.go")); err != nil || fi.Mode().Perm() != 0o444 {
		t.Errorf("x.go: %v %v", fi, err)
	}
	if fi, err := os.Stat(runMod); err != nil || fi.Mode().Perm() != 0o555 {
		t.Errorf("the module directory keeps its mode: %v %v", fi, err)
	}

	// Again, as a second request that brings the same files: the read-only directory is filled
	// again without trouble.
	if _, err := unpack(bytes.NewReader(buf.Bytes()), runHome, runRepo, []string{runDir}); err != nil {
		t.Fatalf("unpacking again: %v", err)
	}
}

func entryNames(t *testing.T, archive []byte) map[string]bool {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string]bool{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		out[h.Name] = true
	}
	return out
}

type entry struct {
	name, body, link string
	typ              byte
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A result comes from a sandbox that ran third-party code: nothing in it may reach beyond the
// checkout and the home directory, touch .git or Zunft's own files for the run, or write
// through a link.
func TestUnpackRefuses(t *testing.T) {
	cases := map[string][]entry{
		"climbs out":          {{name: "home/../../etc/passwd", body: "x"}},
		"absolute":            {{name: "/etc/passwd", body: "x"}},
		"another root":        {{name: "etc/passwd", body: "x"}},
		"the checkout's .git": {{name: "repo/.git/hooks/pre-commit", body: "x"}},
		"Zunft's config":      {{name: "home/run/config/opencode/opencode.json", body: "{}"}},
		"the run directory":   {{name: "home/run/", typ: tar.TypeDir}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			runDir := filepath.Join(home, "run")
			repo := filepath.Join(runDir, "repo")
			write(t, filepath.Join(repo, "go.mod"), "module demo\n")
			if _, err := unpack(bytes.NewReader(archive(t, entries...)), home, repo, []string{runDir}); err == nil {
				t.Fatal("unpacked")
			}
			if _, err := os.Stat(filepath.Join(repo, ".git", "hooks", "pre-commit")); err == nil {
				t.Error("wrote into .git")
			}
		})
	}
	// Links are made last: a file meant for an archive link's target lands in the checkout
	// instead, and the link replaces it afterwards, so nothing is written outside.
	t.Run("an archive link", func(t *testing.T) {
		home := t.TempDir()
		outside := t.TempDir()
		repo := filepath.Join(home, "run", "repo")
		entries := []entry{{name: "repo/out", typ: tar.TypeSymlink, link: outside}, {name: "repo/out/x", body: "x"}}
		if _, err := unpack(bytes.NewReader(archive(t, entries...)), home, repo, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(outside, "x")); err == nil {
			t.Error("the file landed outside")
		}
		if target, err := os.Readlink(filepath.Join(repo, "out")); err != nil || target != outside {
			t.Errorf("the link: %q %v", target, err)
		}
	})
	t.Run("an existing link", func(t *testing.T) {
		home := t.TempDir()
		outside := t.TempDir()
		repo := filepath.Join(home, "run", "repo")
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(repo, "out")); err != nil {
			t.Fatal(err)
		}
		_, err := unpack(bytes.NewReader(archive(t, entry{name: "repo/out/x", body: "x"})), home, repo, nil)
		if err == nil {
			t.Fatal("wrote through a link that was there")
		}
		if _, err := os.Stat(filepath.Join(outside, "x")); err == nil {
			t.Error("the file landed outside")
		}
	})
}

// What a fetch wrote into the checkout stays out of commits unless git ignores it already or the
// request named it: a lock file the command updated belongs in the change, a new vendored
// directory doesn't.
func TestExcludeNew(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	write(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	write(t, filepath.Join(repo, "internal", "keep.go"), "package internal\n")
	if out, err := exec.Command("sh", "-c", "cd "+repo+" && git add -A && git commit -qm first").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	written := []string{"go.sum", "vendor/a/b.go", "vendor/c.go", "internal/gen.go", "node_modules/x.js"}
	for _, p := range written {
		write(t, filepath.Join(repo, p), "x\n")
	}
	left := excludeNew(t.Context(), repo, written, []string{"go.mod", "go.sum"})
	if !slices.Equal(left, []string{"/vendor/", "/internal/gen.go"}) {
		t.Errorf("left out %v", left)
	}
	out, err := exec.Command("git", "-C", repo, "status", "--porcelain", "--untracked-files=all").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "?? go.sum" {
		t.Errorf("git status: %q", got)
	}
}
