package architect_test

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/architect"
	"zunft/internal/core"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

type queue struct{}

func (queue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error            { return nil }
func (queue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (queue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=T"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// Zunft looks for each quote of a design in its file: one it finds keeps the line it's on, one
// it doesn't is marked so (D103).
func TestEvidenceChecked(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	u, err := core.New(pool, slog.Default()).LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	if err != nil {
		t.Fatal(err)
	}
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	if err := os.MkdirAll(filepath.Join(remote, "internal/webhooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	code := "package webhooks\n\n// Receive takes a webhook.\nfunc (h *Handler) Receive(w http.ResponseWriter, r *http.Request) {\n\tbody, _ := io.ReadAll(r.Body)\n}\n"
	if err := os.WriteFile(filepath.Join(remote, "internal/webhooks/handler.go"), []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "add", "-A")
	git(t, remote, "commit", "-q", "-m", "first")

	svc := runs.New(pool, runs.Config{Backend: "process", Harness: "crush", TokenBudget: 1000, ArchitectTimeout: time.Hour, AllowLocalRepos: true}, queue{}, slog.Default())
	repo, err := svc.AddRepo(ctx, u, runs.RepoInput{Name: "billing-api", Remote: remote})
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.CreateDesign(ctx, u, runs.DesignCreate{RepoID: repo.ID, Title: "Verify webhook signatures"})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := svc.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	ev := []runs.DesignEvidence{
		{Repo: "billing-api", Path: "internal/webhooks/handler.go", Line: 9, Quote: "func (h *Handler) Receive("},  // on line 4
		{Repo: "billing-api", Path: "internal/webhooks/handler.go", Line: 5, Quote: "hmac.Equal(sig, expected)"},   // not there
		{Repo: "billing-api", Path: "internal/webhooks/missing.go", Line: 1, Quote: "package webhooks // missing"}, // no such file
	}
	if _, err := svc.SubmitDesign(ctx, run, runs.DesignInput{
		Summary: "Verify where they arrive.", Recommended: 0,
		Options: []runs.DesignOption{{Title: "In the handler", Approach: "Check the signature first.", Evidence: ev}},
		Tickets: []runs.DesignTicket{{Title: "Verify signatures", Repo: "billing-api", Description: "Check it.", Done: []string{"401 for unsigned"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Finish(ctx, run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	run, _ = svc.Run(ctx, run.ID)
	rec := &architect.Recorder{Runs: svc, Cache: repocache.New(t.TempDir(), nil, time.Minute), Log: slog.Default()}
	if err := rec.Record(ctx, run); err != nil {
		t.Fatal(err)
	}
	d, err = svc.Design(ctx, d.ID)
	if err != nil || d.Status != "proposed" || !d.Versions[0].Checked {
		t.Fatalf("design = %+v, %v", d, err)
	}
	got := d.Versions[0].Options[0].Evidence
	if got[0].Found == nil || !*got[0].Found || got[0].Line != 4 || got[0].Excerpt != "func (h *Handler) Receive(w http.ResponseWriter, r *http.Request) {" {
		t.Errorf("the quote that's there: %+v", got[0])
	}
	for _, e := range got[1:] {
		if e.Found == nil || *e.Found || e.Excerpt != "" {
			t.Errorf("a quote that isn't there: %+v", e)
		}
	}
}
