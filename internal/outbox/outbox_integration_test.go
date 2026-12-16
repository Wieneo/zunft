package outbox_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/findings"
	"zunft/internal/githubapp"
	"zunft/internal/outbox"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type queue struct {
	runstest.NoQueue
	mu     sync.Mutex
	outbox []uuid.UUID
}

func (q *queue) EnqueueOutbox(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.outbox = append(q.outbox, id)
	return nil
}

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

type env struct {
	pool   *pgxpool.Pool
	svc    agents.Set
	outbox *outbox.Service
	queue  *queue
	user   core.User
	remote string
	wi     engineer.WorkItem
	// app is the GitHub App, in the tests with a fake GitHub.
	app *githubapp.App
}

func setup(t *testing.T) *env {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	q := &queue{}
	svc := agents.New(pool, runs.Config{TokenBudget: 1000, EngineerTimeout: time.Hour, MaxChangeSetBytes: 1 << 20, AllowLocalRepos: true}, q, slog.Default())
	remote := t.TempDir()
	git(t, remote, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(remote, "stats.go"), []byte("package stats\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "add", "-A")
	git(t, remote, "commit", "-q", "-m", "first")
	repo, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "qa-demo", Remote: remote})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := svc.Engineer.CreateWorkItem(t.Context(), u, engineer.WorkItemInput{RepoID: repo.ID, Title: "Add Median"})
	if err != nil {
		t.Fatal(err)
	}
	return &env{pool: pool, svc: svc, outbox: outbox.New(pool, svc, q, &outbox.GitPusher{Cache: repocache.New(t.TempDir(), nil, time.Minute)}, slog.Default()), queue: q, user: u, remote: remote, wi: wi}
}

// changeSet runs the Engineer once: a commit on the ticket's branch, uploaded and checked.
func (e *env) changeSet(t *testing.T, file string) engineer.ChangeSet {
	run, err := e.svc.Engineer.StartEngineer(t.Context(), e.user, e.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ = e.svc.Runs.Start(t.Context(), run.ID)
	if _, err := e.svc.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Added " + file}); err != nil {
		t.Fatal(err)
	}
	branch := engineer.BranchName(e.wi.ID, e.wi.Title)
	work := filepath.Join(t.TempDir(), "work")
	git(t, "", "clone", "-q", e.remote, work)
	git(t, work, "checkout", "-q", "-b", branch)
	if err := os.WriteFile(filepath.Join(work, file), []byte("package stats\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-q", "-m", "add "+file)
	bundle := filepath.Join(t.TempDir(), "b.bundle")
	git(t, work, "bundle", "create", "-q", bundle, "main.."+branch)
	b, _ := os.ReadFile(bundle)
	cs, err := e.svc.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{
		Branch: branch, BaseSHA: git(t, work, "rev-parse", "main"), HeadSHA: git(t, work, "rev-parse", branch), Bundle: b,
	})
	if err != nil {
		t.Fatal(err)
	}
	cs, err = e.svc.Engineer.FinishCheck(t.Context(), cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, "")
	if err != nil || cs.Status != "ready" {
		t.Fatalf("check: %+v, %v", cs, err)
	}
	if _, err := e.svc.Runs.Finish(t.Context(), run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	return cs
}

// A change Zunft made on its own for a finding waits like any other; whoever acks it takes the
// finding on (D95).
func TestAckFixAcknowledgesFinding(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	store := findings.New(e.pool)
	if _, _, err := store.Report(ctx, []string{"auditor:reliability"}, &e.wi.Repo.ID, []findings.Result{{
		Detector: "auditor:reliability", Fingerprint: "median", Domain: "code", Severity: "high",
		Title: "Median panics on an empty slice", Explanation: "Median indexes the middle element without a length check.",
	}}); err != nil {
		t.Fatal(err)
	}
	cands, err := e.svc.Engineer.FixCandidates(ctx, 10)
	if err != nil || len(cands) != 1 {
		t.Fatalf("candidates: %+v, %v", cands, err)
	}
	if ok, err := e.svc.Engineer.StartFix(ctx, cands[0], 1); !ok || err != nil {
		t.Fatalf("start: %v, %v", ok, err)
	}
	items, _ := e.svc.Engineer.ListWorkItems(ctx, 1)
	wi := items[0]
	if !wi.Automatic || wi.FindingID == nil || *wi.FindingID != cands[0].Finding || wi.LatestRun == nil {
		t.Fatalf("the fix's ticket: %+v", wi)
	}
	// Its first run ends; the next one's change is ready.
	if _, err := e.svc.Runs.Finish(ctx, wi.LatestRun.ID, "failed", "The model went away."); err != nil {
		t.Fatal(err)
	}
	e.wi = wi
	it, err := e.outbox.ProposeChangeSet(ctx, e.changeSet(t, "median.go"))
	if err != nil || it.FindingID == nil || *it.FindingID != cands[0].Finding || !it.Automatic {
		t.Fatalf("propose: %+v, %v", it, err)
	}
	if f, _ := store.Get(ctx, cands[0].Finding); f.Status != "new" || f.Task == nil || !f.Task.Automatic || !f.Task.ChangeWaits {
		t.Errorf("before the ack: %s, %+v", f.Status, f.Task)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if f, _ := store.Get(ctx, cands[0].Finding); f.Status != "acknowledged" || f.Task == nil || f.Task.ChangeWaits {
		t.Errorf("after the ack: %s, %+v", f.Status, f.Task)
	}
}

func TestPushAfterAck(t *testing.T) {
	e := setup(t)
	cs := e.changeSet(t, "median.go")
	it, err := e.outbox.ProposeChangeSet(t.Context(), cs)
	if err != nil || it.Status != "pending" || it.Title != "Push "+cs.Branch+" to qa-demo" || it.Subject != "Add Median" {
		t.Fatalf("propose = %+v, %v", it, err)
	}
	if again, _ := e.outbox.ProposeChangeSet(t.Context(), cs); again.ID != it.ID {
		t.Error("proposing the same change set twice must return the first item")
	}
	if n, _ := e.outbox.CountPending(t.Context()); n != 1 {
		t.Errorf("pending = %d", n)
	}
	// Nothing happens before the ack.
	if err := e.outbox.Execute(t.Context(), it.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.outbox.Get(t.Context(), it.ID); got.Status != "pending" {
		t.Errorf("executing an unacked item must do nothing: %s", got.Status)
	}
	if _, err := e.outbox.Reject(t.Context(), e.user, it.ID, " "); err == nil {
		t.Error("a rejection needs a reason")
	}

	it, err = e.outbox.Ack(t.Context(), e.user, it.ID)
	if err != nil || it.Status != "acked" || it.DecidedBy != "Lena Hoffmann" || len(e.queue.outbox) != 1 {
		t.Fatalf("ack = %+v, %v; queued %v", it, err, e.queue.outbox)
	}
	if _, err := e.outbox.Ack(t.Context(), e.user, it.ID); err == nil {
		t.Error("an acked item can't be acked again")
	}
	if err := e.outbox.Execute(t.Context(), it.ID, false); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(t.Context(), it.ID)
	if it.Status != "done" || !strings.Contains(it.Result, "Pushed "+cs.Branch) {
		t.Errorf("after the push: %+v", it)
	}
	if head := git(t, e.remote, "rev-parse", "refs/heads/"+cs.Branch); head != cs.HeadSHA {
		t.Errorf("the remote's branch is at %s, want %s", head, cs.HeadSHA)
	}
	if git(t, e.remote, "rev-parse", "main") == cs.HeadSHA {
		t.Error("main must stay where it was")
	}
}

func TestRetryAndSupersede(t *testing.T) {
	e := setup(t)
	first := e.changeSet(t, "a.go")
	it, _ := e.outbox.ProposeChangeSet(t.Context(), first)
	second := e.changeSet(t, "b.go")
	newer, _ := e.outbox.ProposeChangeSet(t.Context(), second)
	// A late retry for the older change set must not replace the newer proposal.
	if _, err := e.outbox.ProposeChangeSet(t.Context(), first); !errors.Is(err, outbox.ErrNotLatest) {
		t.Errorf("proposing an older change set: %v", err)
	}
	if n, _ := e.outbox.CountPending(t.Context()); n != 1 {
		t.Errorf("pending = %d, want only the newer proposal", n)
	}
	if old, _ := e.outbox.Get(t.Context(), it.ID); old.Status != "superseded" {
		t.Errorf("the older proposal is %s, want superseded", old.Status)
	}

	// The remote goes away: attempts fail, the last one marks the item failed.
	if err := os.Rename(e.remote, e.remote+"-gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(t.Context(), e.user, newer.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(t.Context(), newer.ID, false); err == nil {
		t.Error("a failed attempt must ask for a retry")
	}
	if err := e.outbox.Execute(t.Context(), newer.ID, true); err != nil {
		t.Fatal(err)
	}
	failed, _ := e.outbox.Get(t.Context(), newer.ID)
	if failed.Status != "failed" || failed.Error == "" || failed.Attempts != 2 {
		t.Errorf("after the last attempt: %+v", failed)
	}
	// Back again, an engineer acks it once more and the push goes through.
	if err := os.Rename(e.remote+"-gone", e.remote); err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(t.Context(), e.user, newer.ID); err != nil {
		t.Fatalf("a failed item can be acked again: %v", err)
	}
	if err := e.outbox.Execute(t.Context(), newer.ID, true); err != nil {
		t.Fatal(err)
	}
	if done, _ := e.outbox.Get(t.Context(), newer.ID); done.Status != "done" {
		t.Errorf("after the retry: %+v", done)
	}
}

func TestRefusesOtherBranches(t *testing.T) {
	_, err := (&outbox.GitPusher{}).Push(t.Context(), runs.Repo{Remote: t.TempDir()}, engineer.ChangeSet{Branch: "main"}, nil, "")
	if err == nil || !strings.Contains(err.Error(), "only zunft/ branches") {
		t.Errorf("Push to main: %v", err)
	}
}
