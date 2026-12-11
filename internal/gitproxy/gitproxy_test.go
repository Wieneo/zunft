package gitproxy_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/gitproxy"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

type noQueue struct{}

func (noQueue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error { return nil }

func git(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (noQueue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }

func (noQueue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

func repoWithCommit(t *testing.T, file string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}} {
		if out, err := git(t, dir, args...); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := git(t, dir, "add", "-A"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := git(t, dir, "commit", "-q", "-m", "first"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return dir
}

func TestGitProxy(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := runs.New(pool, runs.Config{TokenBudget: 1000, QATimeout: time.Minute, AllowLocalRepos: true}, noQueue{}, slog.Default())
	demo, err := svc.AddRepo(t.Context(), u, runs.RepoInput{Name: "demo", Remote: repoWithCommit(t, "demo.txt")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddRepo(t.Context(), u, runs.RepoInput{Name: "secret", Remote: repoWithCommit(t, "secret.txt")}); err != nil {
		t.Fatal(err)
	}
	rr, err := svc.CreateReviewRequest(t.Context(), u, runs.ReviewRequestInput{RepoID: demo.ID, Title: "x", Base: "main", Head: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.StartReview(t.Context(), rr.ID, u.ID, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	rr, _ = svc.ReviewRequest(t.Context(), rr.ID)
	run, token, err := svc.Start(t.Context(), rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(gitproxy.New(svc, nil, slog.Default()))
	defer srv.Close()
	header := "http.extraHeader=Authorization: Bearer " + token
	work := t.TempDir()

	// The run clones its own repository.
	if out, err := git(t, work, "-c", header, "clone", "-q", srv.URL+"/git/demo.git", "demo"); err != nil {
		t.Fatalf("clone: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(work, "demo", "demo.txt")); err != nil {
		t.Fatalf("the clone lacks the file: %v", err)
	}

	// It can't push.
	clone := filepath.Join(work, "demo")
	_, _ = git(t, clone, "-c", "user.email=a@b", "-c", "user.name=A", "commit", "-q", "--allow-empty", "-m", "sneaky")
	if out, err := git(t, clone, "-c", header, "push", "-q", "origin", "HEAD:main"); err == nil {
		t.Errorf("push must be refused, got: %s", out)
	}

	// It can't fetch another repository, nor without its token.
	if out, err := git(t, work, "-c", header, "clone", "-q", srv.URL+"/git/secret.git", "secret"); err == nil {
		t.Errorf("cloning another repository must be refused, got: %s", out)
	}
	if out, err := git(t, work, "clone", "-q", srv.URL+"/git/demo.git", "anon"); err == nil {
		t.Errorf("cloning without a token must be refused, got: %s", out)
	}

	// Once the run has ended, its token is worthless.
	if _, err := svc.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if out, err := git(t, work, "-c", header, "clone", "-q", srv.URL+"/git/demo.git", "late"); err == nil {
		t.Errorf("cloning with a finished run's token must be refused, got: %s", out)
	}
}

// A Compactor run may fetch the repositories its briefing names besides its own (D90), and each
// such fetch is logged; every other repository stays refused.
func TestGitProxyCompactor(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := runs.New(pool, runs.Config{Backend: "process", Harness: "crush", TokenBudget: 1000, AllowLocalRepos: true}, noQueue{}, slog.Default())
	repo := func(name string) runs.Repo {
		r, err := svc.AddRepo(ctx, u, runs.RepoInput{Name: name, Remote: repoWithCommit(t, name+".txt")})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	demo, deploy := repo("demo"), repo("deploy")
	repo("secret")
	ok, err := svc.StartCompaction(ctx, runs.CompactionStart{
		Repo: demo.ID, Findings: []uuid.UUID{uuid.New()}, Key: "k",
		Reads: []runs.ReadRepo{{ID: deploy.ID, Name: deploy.Name, Relation: "deploys this repository"}},
	})
	if err != nil || !ok {
		t.Fatalf("start: %v, %v", ok, err)
	}
	all, _ := svc.ListRuns(ctx, 5)
	run, token, err := svc.Start(ctx, all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gitproxy.New(svc, nil, slog.Default()))
	defer srv.Close()
	header := "http.extraHeader=Authorization: Bearer " + token
	work := t.TempDir()
	if out, err := git(t, work, "-c", header, "clone", "-q", "--depth", "1", srv.URL+"/git/deploy.git", "deploy"); err != nil {
		t.Fatalf("cloning a neighbour: %v: %s", err, out)
	}
	if out, err := git(t, work, "-c", header, "clone", "-q", srv.URL+"/git/secret.git", "secret"); err == nil {
		t.Errorf("cloning an unrelated repository must be refused, got: %s", out)
	}
	var fetches int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = 'run.fetch' AND target = $1 AND details->>'repo' = 'deploy'", run.ID.String()).Scan(&fetches); err != nil || fetches == 0 {
		t.Errorf("the neighbour's fetch isn't in the audit log: %d, %v", fetches, err)
	}
}
