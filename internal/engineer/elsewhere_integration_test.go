package engineer_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/agents/agentstest"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/runs"
)

// A ticket changes one repository (D112). What its Engineer says another one needs, the Architect
// plans as a follow-up in the same case; what the run changed there anyway isn't kept, and is
// planned the same way. A case gets a few such plans and no more; the rest is left to people.
func TestNeedsElsewhere(t *testing.T) {
	e := setupWith(t, 1_000_000, func(c *runs.Config) { c.ArchitectTimeout = time.Hour })
	ctx := t.Context()
	platform, err := e.Runs.AddRepo(ctx, e.User, runs.RepoInput{Name: "platform", Remote: agentstest.GitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	e.Runs.WithReads(func(_ context.Context, repo uuid.UUID, _ string) ([]runs.ReadRepo, error) {
		if repo != e.Repo.ID {
			return nil, nil
		}
		return []runs.ReadRepo{{ID: platform.ID, Name: "platform", Relation: "deploys it"}}, nil
	})
	run := e.EngineerRun(t, "Rename the webhook secret")
	wi, err := e.Engineer.WorkItem(ctx, *run.WorkItemID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.Prompt, "Change only demo") || !strings.Contains(b.Prompt, "`elsewhere`") || strings.Contains(b.Prompt, "git -C ../neighbours") {
		t.Errorf("the Engineer must learn that it changes its own repository only, and names what another needs:\n%s", b.Prompt)
	}

	var invalid *core.ValidationError
	if _, err := e.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Renamed it.", Elsewhere: []engineer.Need{{Repo: "platform"}}}); !errors.As(err, &invalid) {
		t.Errorf("a need without what must change: %v", err)
	}
	if _, err := e.Engineer.SubmitResult(ctx, run, engineer.ResultInput{
		Summary:   "Renamed the secret in the service.",
		Elsewhere: []engineer.Need{{Repo: "platform", Change: "Rename WEBHOOK_SECRET to WEBHOOK_KEY in the chart's values."}},
	}); err != nil {
		t.Fatal(err)
	}
	designs, err := e.Architect.DesignsForCase(ctx, wi.CaseID)
	if err != nil || len(designs) != 1 {
		t.Fatalf("the follow-up's design: %+v, %v", designs, err)
	}
	if d := designs[0]; d.Repo.ID != platform.ID || d.Title != "Follow-up in platform: Rename the webhook secret" || d.Status != "drafting" || d.CreatedBy != "Lena Hoffmann" ||
		d.LatestRun == nil || d.LatestRun.Role != "architect" || !strings.Contains(d.Ask, "Rename WEBHOOK_SECRET to WEBHOOK_KEY") || !strings.Contains(d.Ask, "in demo needs a change in platform") {
		t.Errorf("the follow-up: %+v", d)
	}

	// The run changed platform anyway: that isn't kept, and the Architect plans what it needs.
	a, h := strings.Repeat("a", 40), strings.Repeat("c", 40)
	cs, err := e.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: b.Branch, BaseSHA: a, HeadSHA: h, Bundle: []byte("bundle"), Elsewhere: []string{"platform"}})
	if err != nil || cs.Status != "checking" || len(e.Queue.Checks) != 1 {
		t.Fatalf("upload = %+v, %v", cs, err)
	}
	if designs, _ = e.Architect.DesignsForCase(ctx, wi.CaseID); len(designs) != 2 || !strings.Contains(designs[0].Ask, "wasn't kept") {
		t.Fatalf("after the upload: %d designs, the newest asks %q", len(designs), designs[0].Ask)
	}
	events, _ := e.Runs.Events(ctx, run.ID, 0, 100)
	noted := false
	for _, ev := range events {
		noted = noted || strings.Contains(string(ev.Data), "The run also changed platform")
	}
	if !noted {
		t.Error("the transcript doesn't say that the change to platform wasn't kept")
	}

	// A case has room for a few plans. What goes beyond them is left for the people who review
	// the change, in its summary.
	next, err := e.Engineer.CreateWorkItem(ctx, e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: "Rotate the key", Case: &wi.CaseID, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run2, _, err := e.Runs.Start(ctx, next.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs2, err := e.Engineer.SubmitResult(ctx, run2, engineer.ResultInput{Summary: "Rotated it.", Elsewhere: []engineer.Need{
		{Repo: "platform", Change: "Mount the new key in the chart."},
		{Repo: "gateway", Change: "Accept the new key at the gateway."},
		{Repo: "docs", Change: "Describe the rotation in the runbook."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if designs, _ = e.Architect.DesignsForCase(ctx, wi.CaseID); len(designs) != 4 {
		t.Errorf("the case's designs = %d, want 4", len(designs))
	}
	if !strings.Contains(cs2.Summary, "not planned by Zunft:\n- docs: Describe the rotation in the runbook.") || strings.Contains(cs2.Summary, "- gateway") {
		t.Errorf("the need that wasn't planned belongs in the summary:\n%s", cs2.Summary)
	}
	// A repository Zunft doesn't know is planned from the ticket's own.
	for _, d := range designs {
		if strings.HasPrefix(d.Title, "Follow-up in gateway") && d.Repo.ID != e.Repo.ID {
			t.Errorf("gateway's follow-up is planned in %s", d.Repo.Name)
		}
	}

	// Where the Architect doesn't run, every need is left to people.
	alone := agents.New(e.Pool, runs.Config{Backend: "process", Harness: "crush", TokenBudget: 1000, EngineerTimeout: time.Hour, AllowLocalRepos: true,
		Roles: []string{runs.RoleEngineer}}, e.Queue, slog.Default())
	lone, err := alone.Engineer.CreateWorkItem(ctx, e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: "Tidy up", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run3, _, err := alone.Runs.Start(ctx, lone.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs3, err := alone.Engineer.SubmitResult(ctx, run3, engineer.ResultInput{Summary: "Tidied.", Elsewhere: []engineer.Need{{Repo: "platform", Change: "Drop the old value from the chart."}}})
	if err != nil || !strings.Contains(cs3.Summary, "- platform: Drop the old value from the chart.") {
		t.Errorf("without the Architect: %q, %v", cs3.Summary, err)
	}
	if ds, _ := alone.Architect.DesignsForCase(ctx, lone.CaseID); len(ds) != 0 {
		t.Errorf("a design although the Architect doesn't run: %+v", ds)
	}
}
