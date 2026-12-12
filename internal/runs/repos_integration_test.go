package runs_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/runs"
)

// An Engineer run may change the repositories related to its ticket's; QA and the next round see
// those changes too (D92).
func TestChangeAcrossRepos(t *testing.T) {
	e := setupWith(t, 1_000_000, func(c *runs.Config) { c.QABeforeAck = true })
	ctx := t.Context()
	platform, err := e.svc.Runs.AddRepo(ctx, e.user, runs.RepoInput{Name: "platform", Remote: gitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Runs.WithReads(func(_ context.Context, repo uuid.UUID, _ string) ([]runs.ReadRepo, error) {
		if repo != e.repo.ID {
			return nil, nil
		}
		return []runs.ReadRepo{{ID: platform.ID, Name: "platform", Relation: "deploys it"}}, nil
	})
	run := e.engineerRun(t, "Rename the webhook secret")
	b, err := e.svc.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.Prompt, "git -C ../neighbours/<name>") || len(b.Parts) != 0 {
		t.Errorf("the Engineer must learn it may change related repositories; parts %v", b.Parts)
	}
	if _, err := e.svc.Runs.SubmitResult(ctx, run, runs.ResultInput{Summary: "Renamed it in the chart."}); err != nil {
		t.Fatal(err)
	}
	a, h := strings.Repeat("a", 40), strings.Repeat("c", 40)
	var invalid *core.ValidationError
	for _, bad := range []runs.RepoUpload{
		{Repo: "elsewhere", Branch: b.Branch, BaseSHA: a, HeadSHA: h, Bundle: []byte("x")},
		{Repo: "platform", Branch: "zunft/other", BaseSHA: a, HeadSHA: h, Bundle: []byte("x")},
		{Repo: "platform", Branch: b.Branch, BaseSHA: a, HeadSHA: h},
	} {
		if _, err := e.svc.Runs.UploadChangeSet(ctx, run, runs.Upload{Branch: b.Branch, Repos: []runs.RepoUpload{bad}}); !errors.As(err, &invalid) {
			t.Errorf("upload %+v: %v, want a validation error", bad, err)
		}
	}
	// Only the related repository changed: the change set still has something to check.
	cs, err := e.svc.Runs.UploadChangeSet(ctx, run, runs.Upload{Branch: b.Branch, Repos: []runs.RepoUpload{{Repo: "platform", Branch: b.Branch, BaseSHA: a, HeadSHA: h, Bundle: []byte("bundle")}}})
	if err != nil || cs.Status != "checking" || len(e.queue.checks) != 1 {
		t.Fatalf("upload = %+v, %v", cs, err)
	}
	tc, err := e.svc.Runs.ChangeSetToCheck(ctx, cs.ID)
	if err != nil || len(tc.Bundle) != 0 || len(tc.Repos) != 1 || tc.Repos[0].Repo.ID != platform.ID || string(tc.Repos[0].Bundle) != "bundle" {
		t.Fatalf("to check = %+v, %v", tc, err)
	}
	if _, err := e.svc.Runs.Finish(ctx, run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if cs, err = e.svc.Runs.FinishCheck(ctx, cs.ID, []runs.Check{{Name: "platform: No secrets", OK: true}}, nil, ""); err != nil || cs.Status != "reviewing" {
		t.Fatalf("check = %+v, %v", cs, err)
	}
	wi, err := e.svc.Runs.WorkItem(ctx, cs.WorkItemID)
	if err != nil || wi.ChangeSet == nil || len(wi.ChangeSet.Repos) != 1 || wi.ChangeSet.Repos[0].Repo != "platform" {
		t.Fatalf("the ticket's change set = %+v, %v", wi.ChangeSet, err)
	}

	// QA reviews it with the related repository's change put on its checkout.
	full, _ := e.svc.Runs.ChangeSet(ctx, cs.ID)
	qb := e.review(t, full, "request_changes")
	if qb.Continue || len(qb.Parts) != 1 || qb.Parts[0].Repo != "platform" || qb.Parts[0].Head != h || !strings.Contains(qb.Prompt, "git -C ../neighbours/platform diff zunft-base...HEAD") {
		t.Errorf("QA's briefing: continue %v, parts %+v", qb.Continue, qb.Parts)
	}
	if _, err := e.svc.Runs.MoveReviewedChangeSet(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	// The next round starts from those commits.
	rev, _, err := e.svc.Runs.Start(ctx, e.latestRun(t, cs.WorkItemID).ID)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := e.svc.Runs.Briefing(ctx, rev)
	if err != nil || len(rb.Parts) != 1 || rb.Parts[0].Base != a || !strings.Contains(rb.Prompt, "The previous run's commits in platform are on their branches already.") {
		t.Errorf("the revising run's briefing: parts %+v, %v", rb.Parts, err)
	}
}
