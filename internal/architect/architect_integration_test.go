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

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type queue struct{ runstest.NoQueue }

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

	svc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, Architect: architect.Config{Timeout: time.Hour}}, queue{}, slog.Default())
	repo, err := svc.Runs.AddRepo(ctx, u, runs.RepoInput{Name: "billing-api", Remote: remote})
	if err != nil {
		t.Fatal(err)
	}
	// A related repository the design may name.
	chart := t.TempDir()
	git(t, chart, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(chart, "values.yaml"), []byte("webhook:\n  secret: old-name\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, chart, "add", "-A")
	git(t, chart, "commit", "-q", "-m", "first")
	platform, err := svc.Runs.AddRepo(ctx, u, runs.RepoInput{Name: "platform", Remote: chart})
	if err != nil {
		t.Fatal(err)
	}
	svc.Runs.WithReads(func(_ context.Context, id uuid.UUID, _ string) ([]runs.ReadRepo, error) {
		if id != repo.ID {
			return nil, nil
		}
		return []runs.ReadRepo{{ID: platform.ID, Name: "platform", Relation: "deploys it"}}, nil
	})
	d, err := svc.Architect.CreateDesign(ctx, u, architect.DesignCreate{RepoID: repo.ID, Title: "Verify webhook signatures"})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := svc.Runs.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	ev := []architect.DesignEvidence{
		{Repo: "billing-api", Path: "internal/webhooks/handler.go", Line: 9, Quote: "func (h *Handler) Receive("},                // on line 4
		{Repo: "billing-api", Path: "billing-api/internal/webhooks/handler.go", Line: 5, Quote: "body, _ := io.ReadAll(r.Body)"}, // the repository's name in front
		{Repo: "billing-api", Path: "platform/values.yaml", Line: 2, Quote: "secret: old-name"},                                  // in the related repository, named in the path
		{Repo: "billing-api", Path: "internal/webhooks/handler.go", Line: 5, Quote: "hmac.Equal(sig, expected)"},                 // not there
		{Repo: "billing-api", Path: "internal/webhooks/missing.go", Line: 1, Quote: "package webhooks // missing"},               // no such file
	}
	if _, err := svc.Architect.SubmitDesign(ctx, run, architect.DesignInput{
		Summary: "Verify where they arrive.", Recommended: 0,
		Options: []architect.DesignOption{{Title: "In the handler", Approach: "Check the signature first.", Evidence: ev}},
		Tickets: []architect.DesignTicket{{Title: "Verify signatures", Repo: "billing-api", Description: "Check it.", Done: []string{"401 for unsigned"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	run, _ = svc.Runs.Run(ctx, run.ID)
	rec := &architect.Recorder{Designs: svc.Architect, Cache: repocache.New(t.TempDir(), nil, time.Minute), Log: slog.Default()}
	if err := rec.Record(ctx, run); err != nil {
		t.Fatal(err)
	}
	d, err = svc.Architect.Design(ctx, d.ID)
	if err != nil || d.Status != enum.DesignProposed || !d.Versions[0].Checked {
		t.Fatalf("design = %+v, %v", d, err)
	}
	got := d.Versions[0].Options[0].Evidence
	if got[0].Found == nil || !*got[0].Found || got[0].Line != 4 || got[0].Excerpt != "func (h *Handler) Receive(w http.ResponseWriter, r *http.Request) {" {
		t.Errorf("the quote that's there: %+v", got[0])
	}
	if got[1].Found == nil || !*got[1].Found || got[1].Path != "internal/webhooks/handler.go" || got[1].Line != 5 {
		t.Errorf("the quote with the repository's name in front of its path: %+v", got[1])
	}
	if got[2].Found == nil || !*got[2].Found || got[2].Repo != "platform" || got[2].Path != "values.yaml" {
		t.Errorf("the quote in the related repository whose name is in front of its path: %+v", got[2])
	}
	for _, e := range got[3:] {
		if e.Found == nil || *e.Found || e.Excerpt != "" {
			t.Errorf("a quote that isn't there: %+v", e)
		}
	}
}
