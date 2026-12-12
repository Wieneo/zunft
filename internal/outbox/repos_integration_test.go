package outbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/engineer"
	"zunft/internal/runs"
)

// One ack pushes a change in every repository it spans (D92).
func TestPushAcrossRepos(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	other := t.TempDir()
	git(t, other, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(other, "values.yaml"), []byte("secret: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, other, "add", "-A")
	git(t, other, "commit", "-q", "-m", "first")
	platform, err := e.svc.Runs.AddRepo(ctx, e.user, runs.RepoInput{Name: "platform", Remote: other})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Runs.WithReads(func(context.Context, uuid.UUID, string) ([]runs.ReadRepo, error) {
		return []runs.ReadRepo{{ID: platform.ID, Name: "platform", Relation: "deploys it"}}, nil
	})

	run, err := e.svc.Engineer.StartEngineer(ctx, e.user, e.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ = e.svc.Runs.Start(ctx, run.ID)
	if _, err := e.svc.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Renamed the secret in both."}); err != nil {
		t.Fatal(err)
	}
	branch := engineer.BranchName(e.wi.ID, e.wi.Title)
	change := func(remote, file, content string) (base, head string, bundle []byte) {
		work := filepath.Join(t.TempDir(), "work")
		git(t, "", "clone", "-q", remote, work)
		git(t, work, "checkout", "-q", "-b", branch)
		if err := os.WriteFile(filepath.Join(work, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, work, "add", "-A")
		git(t, work, "commit", "-q", "-m", "change "+file)
		path := filepath.Join(t.TempDir(), "b.bundle")
		git(t, work, "bundle", "create", "-q", path, "main.."+branch)
		b, _ := os.ReadFile(path)
		return git(t, work, "rev-parse", "main"), git(t, work, "rev-parse", branch), b
	}
	base, head, bundle := change(e.remote, "stats.go", "package stats // new\n")
	obase, ohead, obundle := change(other, "values.yaml", "secret: new\n")
	cs, err := e.svc.Engineer.UploadChangeSet(ctx, run, engineer.Upload{
		Branch: branch, BaseSHA: base, HeadSHA: head, Bundle: bundle,
		Repos: []engineer.RepoUpload{{Repo: "platform", Branch: branch, BaseSHA: obase, HeadSHA: ohead, Bundle: obundle}},
	})
	if err != nil || cs.Status != "checking" {
		t.Fatalf("upload = %+v, %v", cs, err)
	}
	if err := e.svc.Engineer.RecordRepoCheck(ctx, cs.ID, platform.ID, []engineer.Check{{Name: "No secrets", OK: true}}, []engineer.File{{Path: "values.yaml", Added: 1, Deleted: 1}}, "diff\n"); err != nil {
		t.Fatal(err)
	}
	if cs, err = e.svc.Engineer.FinishCheck(ctx, cs.ID, []engineer.Check{{Name: "No secrets", OK: true}, {Name: "platform: No secrets", OK: true}}, nil, ""); err != nil || cs.Status != "ready" {
		t.Fatalf("check = %+v, %v", cs, err)
	}
	if _, err := e.svc.Runs.Finish(ctx, run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	full, err := e.svc.Engineer.ChangeSet(ctx, cs.ID)
	if err != nil || len(full.Repos) != 1 || full.Repos[0].Repo != "platform" || full.Repos[0].Diff != "diff\n" || len(full.Repos[0].Files) != 1 {
		t.Fatalf("parts = %+v, %v", full.Repos, err)
	}

	it, err := e.outbox.ProposeChangeSet(ctx, full)
	if err != nil || it.Title != "Push "+branch+" to qa-demo and platform" {
		t.Fatalf("propose = %+v, %v", it, err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, false); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	if it.Status != "done" || !strings.Contains(it.Result, "to qa-demo") || !strings.Contains(it.Result, "to platform") {
		t.Errorf("after the push: %+v", it)
	}
	if got := git(t, e.remote, "rev-parse", "refs/heads/"+branch); got != head {
		t.Errorf("qa-demo's branch is at %s, want %s", got, head)
	}
	if got := git(t, other, "rev-parse", "refs/heads/"+branch); got != ohead {
		t.Errorf("platform's branch is at %s, want %s", got, ohead)
	}
}
