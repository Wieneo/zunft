package organizer_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zunft/internal/organizer"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=T"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCount(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "a.go", "package a\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "base")
	git(t, dir, "checkout", "-qb", "feature")
	write(t, dir, "a.go", "package a\n\nfunc A() {}\n")
	write(t, dir, "pkg/b b.go", strings.Repeat("// line\n", 100))
	write(t, dir, "logo.png", "\x89PNG\x00\x01\x02")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "change")
	// A commit on main after the branch point doesn't count: base...head.
	git(t, dir, "checkout", "-q", "main")
	write(t, dir, "c.go", "package c\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "main moves on")

	files, err := organizer.Count(t.Context(), dir, "main", "feature")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("files = %+v", files)
	}
	byPath := map[string]organizer.ChangedFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	if f := byPath["a.go"]; f.Added != 2 || f.Deleted != 0 || f.Bytes == 0 {
		t.Errorf("a.go = %+v", f)
	}
	if f := byPath["pkg/b b.go"]; f.Added != 100 || f.Bytes < 800 {
		t.Errorf("pkg/b b.go = %+v", f)
	}
	if f := byPath["logo.png"]; !f.Binary {
		t.Errorf("logo.png = %+v", f)
	}
	if _, err := organizer.Count(t.Context(), dir, "main", "nope"); err == nil {
		t.Error("an unknown ref must be an error")
	}
}

func TestSplit(t *testing.T) {
	f := func(p string, tokens int) organizer.ChangedFile {
		return organizer.ChangedFile{Path: p, Bytes: tokens * 4}
	}
	l := organizer.Limits{PartTokens: 100, MaxParts: 4}

	// Small: one run. Lock files and vendored code don't count.
	small, err := organizer.Split([]organizer.ChangedFile{f("a/x.go", 60), f("go.sum", 500), f("vendor/m/y.go", 900)}, l)
	if err != nil || len(small.Parts) != 0 || small.Tokens != 60 || len(small.Skipped) != 2 {
		t.Fatalf("small = %+v, %v", small, err)
	}

	// Large: a directory stays together; neighbours share a part while it has room; a directory
	// larger than a part is split.
	large, err := organizer.Split([]organizer.ChangedFile{
		f("api/a.go", 40), f("api/b.go", 40),
		f("core/c.go", 30),
		f("db/d.go", 20), f("db/e.go", 20),
		f("web/big1.ts", 80), f("web/big2.ts", 80),
	}, l)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range large.Parts {
		got = append(got, p.Title+"="+strings.Join(p.Files, ","))
	}
	want := []string{
		"api=api/a.go,api/b.go",
		"core and db=core/c.go,db/d.go,db/e.go",
		"web=web/big1.ts",
		"web=web/big2.ts",
	}
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Errorf("parts:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Too large for the limit on parts.
	var many []organizer.ChangedFile
	for _, d := range []string{"a", "b", "c", "d", "e"} {
		many = append(many, f(d+"/x.go", 90))
	}
	if _, err := organizer.Split(many, l); !errors.Is(err, organizer.ErrTooLarge) {
		t.Errorf("err = %v", err)
	}
}
