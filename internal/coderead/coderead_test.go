package coderead_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/coderead"
	"zunft/internal/core"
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

// sample makes a repository with a few files and returns a reader on a cache that hasn't cloned
// it yet.
func sample(t *testing.T) (*coderead.Local, uuid.UUID, string) {
	t.Helper()
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	var long strings.Builder
	for i := 1; i <= 1000; i++ {
		fmt.Fprintf(&long, "line %d\n", i)
	}
	for name, content := range map[string]string{
		"README.md":         "# billing\n",
		"cmd/api/main.go":   "package main\n\nfunc main() {\n\tretryPayment(3)\n}\n",
		"internal/retry.go": "package internal\n\n// RetryPayment tries a failed payment again.\nfunc RetryPayment(times int) {}\n",
		"docs/long.txt":     long.String(),
		"logo.bin":          "\x00\x01\x02",
	} {
		p := filepath.Join(remote, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, remote, "add", "-A")
	git(t, remote, "commit", "-q", "-m", "first")
	head := git(t, remote, "rev-parse", "HEAD")
	id := uuid.New()
	l := &coderead.Local{
		Cache: repocache.New(t.TempDir(), nil, time.Hour),
		Repo: func(_ context.Context, got uuid.UUID) (repocache.Repo, error) {
			if got != id {
				return repocache.Repo{}, core.ErrNotFound
			}
			return repocache.Repo{ID: id, Remote: remote, DefaultBranch: "main"}, nil
		},
	}
	return l, id, head
}

// The same reads, from the worker's clones directly and through its handler.
func TestReads(t *testing.T) {
	local, id, head := sample(t)
	token := coderead.Token("a key")
	srv := httptest.NewServer(coderead.Handler(local, token, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	for name, r := range map[string]coderead.Reader{
		"local":  local,
		"remote": &coderead.Remote{Base: srv.URL, Token: token},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()

			// A directory's entries, directories marked; however the model writes the path.
			root, err := r.List(ctx, id, "")
			if err != nil || strings.Join(root.Entries, " ") != "README.md cmd/ docs/ internal/ logo.bin" || root.Commit != head {
				t.Fatalf("root = %+v, %v", root, err)
			}
			for _, dir := range []string{"cmd/api", "/cmd/api/", "./cmd/api"} {
				l, err := r.List(ctx, id, dir)
				if err != nil || strings.Join(l.Entries, " ") != "main.go" {
					t.Errorf("list %q = %+v, %v", dir, l, err)
				}
			}

			// Nothing leads out of the repository.
			if l, err := r.List(ctx, id, "../../etc/.."); err != nil || len(l.Entries) != 5 {
				t.Errorf("outside = %+v, %v", l, err)
			}

			// A file whole, a range of it, and a long one up to what one read gives.
			f, err := r.Read(ctx, id, "internal/retry.go", 0, 0)
			if err != nil || f.From != 1 || f.To != 4 || f.Lines != 4 || !strings.Contains(f.Text, "func RetryPayment") {
				t.Errorf("read = %+v, %v", f, err)
			}
			f, err = r.Read(ctx, id, "docs/long.txt", 10, 12)
			if err != nil || f.Text != "line 10\nline 11\nline 12\n" || f.Lines != 1000 {
				t.Errorf("range = %+v, %v", f, err)
			}
			f, err = r.Read(ctx, id, "docs/long.txt", 0, 0)
			if err != nil || f.From != 1 || f.To != coderead.MaxLines {
				t.Errorf("long = %d..%d, %v", f.From, f.To, err)
			}

			// A search finds lines whatever their case, in a directory or everywhere, and reads
			// what isn't a regular expression as plain text.
			m, err := r.Search(ctx, id, "retrypayment", "", "", 0)
			if err != nil || len(m.Hits) != 3 {
				t.Fatalf("search = %+v, %v", m, err)
			}
			m, err = r.Search(ctx, id, "retrypayment", "cmd", "", 0)
			if err != nil || len(m.Hits) != 1 || m.Hits[0] != (coderead.Hit{Path: "cmd/api/main.go", Line: 4, Text: "retryPayment(3)"}) {
				t.Errorf("search in cmd = %+v, %v", m, err)
			}
			m, err = r.Search(ctx, id, "retryPayment(3", "", "", 0)
			if err != nil || len(m.Hits) != 1 {
				t.Errorf("plain text = %+v, %v", m, err)
			}
			m, err = r.Search(ctx, id, "line", "docs", "", 0)
			if err != nil || len(m.Hits) != coderead.MaxHits || !m.More {
				t.Errorf("many = %d, more %v, %v", len(m.Hits), m.More, err)
			}
			if m, err = r.Search(ctx, id, "nowhere to be found", "", "", 0); err != nil || len(m.Hits) != 0 {
				t.Errorf("nothing = %+v, %v", m, err)
			}
			// Files by their name at any depth, or a glob; and fewer hits when asked.
			m, err = r.Search(ctx, id, "package", "", "*.go", 0)
			if err != nil || len(m.Hits) != 2 {
				t.Errorf("in *.go = %+v, %v", m, err)
			}
			m, err = r.Search(ctx, id, "package", "", "retry.go", 0)
			if err != nil || len(m.Hits) != 1 || m.Hits[0].Path != "internal/retry.go" {
				t.Errorf("in retry.go = %+v, %v", m, err)
			}
			m, err = r.Search(ctx, id, "line", "", "long.txt", 3)
			if err != nil || len(m.Hits) != 3 || !m.More {
				t.Errorf("three of them = %d, more %v, %v", len(m.Hits), m.More, err)
			}

			// What can't be read says why, in words a model can act on.
			for what, read := range map[string]func() error{
				"missing file": func() error { _, err := r.Read(ctx, id, "nope.go", 0, 0); return err },
				"a directory":  func() error { _, err := r.Read(ctx, id, "cmd", 0, 0); return err },
				"binary":       func() error { _, err := r.Read(ctx, id, "logo.bin", 0, 0); return err },
				"past the end": func() error { _, err := r.Read(ctx, id, "README.md", 9, 0); return err },
				"missing dir":  func() error { _, err := r.List(ctx, id, "nope"); return err },
				"no pattern":   func() error { _, err := r.Search(ctx, id, " ", "", "", 0); return err },
				"odd files":    func() error { _, err := r.Search(ctx, id, "a", "", "../x", 0); return err },
			} {
				if _, ok := errors.AsType[*core.ValidationError](read()); !ok {
					t.Errorf("%s: %v", what, read())
				}
			}
			if _, err := r.List(ctx, uuid.New(), ""); !errors.Is(err, core.ErrNotFound) {
				t.Errorf("unknown repository: %v", err)
			}
		})
	}
}

// Without the token nothing is read.
func TestHandlerNeedsTheToken(t *testing.T) {
	local, id, _ := sample(t)
	srv := httptest.NewServer(coderead.Handler(local, coderead.Token("a key"), slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	if _, err := (&coderead.Remote{Base: srv.URL, Token: "wrong"}).List(t.Context(), id, ""); err == nil {
		t.Error("a wrong token was accepted")
	}
	// A worker without a key refuses even an empty token.
	open := httptest.NewServer(coderead.Handler(local, coderead.Token(""), slog.New(slog.DiscardHandler)))
	t.Cleanup(open.Close)
	if _, err := (&coderead.Remote{Base: open.URL, Token: "x"}).List(t.Context(), id, ""); err == nil {
		t.Error("a worker without a key read for someone")
	}
}
