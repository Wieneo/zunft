package codeprint_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zunft/internal/codeprint"
)

const ledgerGo = `package ledger

// Post books an entry; entries in another currency are converted at the day's rate first.
func Post(ctx context.Context, e Entry, currency string) error {
	if e.Cents == 0 {
		return errors.New("empty entry")
	}
	rate, err := rates.ForDay(ctx, currency, time.Now())
	if err != nil {
		return fmt.Errorf("ledger: no rate for %s: %w", currency, err)
	}
	e.Cents = e.Cents * rate.Numerator / rate.Denominator
	return store(ctx, e)
}
`

const license = `Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file except in compliance with the License.`

func repo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=T"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	for name, content := range map[string]string{"ledger/ledger.go": ledgerGo, "LICENSE": license, "vendor/x/x.go": "package x // " + strings.Repeat("vendored words here ", 20)} {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-qm", "x")
	return dir, run("rev-parse", "HEAD")
}

func TestOverlap(t *testing.T) {
	dir, head := repo(t)
	hs, err := codeprint.Build(t.Context(), dir, head)
	if err != nil || len(hs) == 0 {
		t.Fatalf("build: %d shingles, %v", len(hs), err)
	}
	prints := map[string][]uint64{"payments": hs}
	for _, tc := range []struct {
		name, text string
		copied     bool
	}{
		{"the code, as is", "Why does this fail?\n" + ledgerGo[100:400], true},
		{"the code, reformatted on one line", "In Go: rate, err := rates.ForDay(ctx, currency, time.Now()); if err != nil { return fmt.Errorf(\"ledger: no rate for %s: %w\", currency, err) } — how do I test this?", true},
		{"the comment, quoted in a sentence", "Our rule: Post books an entry; entries in another currency are converted at the day's rate first. Is that a good design?", true},
		// Twelve words in a row are one shingle; it takes thirteen, so idioms don't trip it.
		{"twelve shared words", "We post entries; entries in another currency are converted at the day's rate first. Is that a good design?", false},
		{"a generic question", "How should a Go service convert money between currencies at a daily exchange rate, and where should the rate lookup live?", false},
		{"a made-up example", "func Convert(amount int64, rate Rate) int64 { return amount * rate.Num / rate.Den } — overflow risks?", false},
		{"licence text isn't ours", license, false},
		{"vendored code isn't ours", strings.Repeat("vendored words here ", 5), false},
	} {
		m, ok := codeprint.Overlap(prints, tc.text)
		if ok != tc.copied {
			t.Errorf("%s: copied = %v (%q), want %v", tc.name, ok, m.Passage, tc.copied)
		}
		if ok && m.Repo != "payments" {
			t.Errorf("%s: repo %q", tc.name, m.Repo)
		}
	}
}
