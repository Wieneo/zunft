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
	"zunft/internal/architect"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// A ticket changes one repository (D112). What its Engineer says another one needs, the Architect
// plans as a follow-up in the same case, for that repository alone. Nothing is planned for a
// repository the case has work in already, which is most likely the plan's other task; nor what
// the run changed there anyway, which isn't kept. A repository Zunft doesn't know, and whatever
// goes beyond a case's few plans, is left to people.
func TestNeedsElsewhere(t *testing.T) {
	e := setupWith(t, 1_000_000, func(c *agents.Config) { c.Architect.Timeout = time.Hour })
	ctx := t.Context()
	repos := map[string]runs.Repo{}
	for _, name := range []string{"platform", "gateway", "docs", "charts", "infra"} {
		r, err := e.Runs.AddRepo(ctx, e.User, runs.RepoInput{Name: name, Remote: agentstest.GitRepo(t)})
		if err != nil {
			t.Fatal(err)
		}
		repos[name] = r
	}
	platform := repos["platform"]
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
	cs1, err := e.Engineer.SubmitResult(ctx, run, engineer.ResultInput{
		Summary: "Renamed the secret in the service.",
		Elsewhere: []engineer.Need{
			{Repo: "platform", Change: "Rename WEBHOOK_SECRET to WEBHOOK_KEY in the chart's values."},
			{Repo: "nowhere", Change: "Tell the people who run it."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cs1.Summary, "not planned by Zunft:\n- nowhere: Tell the people who run it.") || strings.Contains(cs1.Summary, "- platform") {
		t.Errorf("a repository Zunft doesn't know is left to people, in the summary:\n%s", cs1.Summary)
	}
	designs, err := e.Architect.DesignsForCase(ctx, wi.CaseID)
	if err != nil || len(designs) != 1 {
		t.Fatalf("the follow-up's design: %+v, %v", designs, err)
	}
	follow := designs[0]
	if follow.Repo.ID != platform.ID || follow.Title != "Follow-up in platform: Rename the webhook secret" || follow.Status != enum.DesignDrafting || follow.CreatedBy != "Lena Hoffmann" ||
		follow.LatestRun == nil || follow.LatestRun.Role != "architect" || !strings.Contains(follow.Ask, "Rename WEBHOOK_SECRET to WEBHOOK_KEY") || !strings.Contains(follow.Ask, "in demo needs a change in platform") {
		t.Errorf("the follow-up: %+v", follow)
	}

	// The run changed platform anyway: that isn't kept. The follow-up for platform is on its way
	// already, so nothing more is planned.
	a, h := strings.Repeat("a", 40), strings.Repeat("c", 40)
	cs, err := e.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: b.Branch, BaseSHA: a, HeadSHA: h, Bundle: []byte("bundle"), Elsewhere: []string{"platform"}})
	if err != nil || cs.Status != enum.ChangeSetChecking || len(e.Queue.Checks) != 1 {
		t.Fatalf("upload = %+v, %v", cs, err)
	}
	if designs, _ = e.Architect.DesignsForCase(ctx, wi.CaseID); len(designs) != 1 {
		t.Fatalf("after the upload: %d designs, want the one follow-up", len(designs))
	}
	events, _ := e.Runs.Events(ctx, run.ID, 0, 100)
	noted := false
	for _, ev := range events {
		noted = noted || strings.Contains(string(ev.Data), "The run also changed platform. That isn't kept")
	}
	if !noted {
		t.Error("the transcript doesn't say that the change to platform wasn't kept")
	}

	// The follow-up plans platform alone: one ticket, there.
	arch, _, err := e.Runs.Start(ctx, follow.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ab, _ := e.Runs.Briefing(ctx, arch); !strings.Contains(ab.Prompt, "This plan is a follow-up") || strings.Contains(ab.Prompt, "one ticket for each repository that changes") {
		t.Errorf("the follow-up's prompt:\n%s", ab.Prompt)
	}
	plan := architect.DesignInput{
		Summary: "The chart sets the old name.", Recommended: 0,
		Options: []architect.DesignOption{{Title: "Rename it in the chart", Approach: "Change the value's name.", Evidence: []architect.DesignEvidence{{Repo: "platform", Path: "values.yaml", Line: 3, Quote: "WEBHOOK_SECRET: x"}}}},
		Tickets: []architect.DesignTicket{
			{Title: "Rename the secret in the chart", Repo: "platform", Description: "Rename it.", Done: []string{"The chart sets WEBHOOK_KEY"}},
			{Title: "Rename the secret in the service", Repo: "demo", Description: "Rename it.", Done: []string{"The service reads WEBHOOK_KEY"}},
		},
	}
	if _, err := e.Architect.SubmitDesign(ctx, arch, plan); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "for platform alone") {
		t.Errorf("a follow-up that plans the first repository again: %v", err)
	}
	plan.Tickets = plan.Tickets[:1]
	if _, err := e.Architect.SubmitDesign(ctx, arch, plan); err != nil {
		t.Fatal(err)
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
		{Repo: "charts", Change: "Bump the chart's version."},
		{Repo: "infra", Change: "Add the key to the secret store."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if designs, _ = e.Architect.DesignsForCase(ctx, wi.CaseID); len(designs) != 4 {
		t.Errorf("the case's designs = %d, want 4", len(designs))
	}
	if !strings.Contains(cs2.Summary, "not planned by Zunft:\n- infra: Add the key to the secret store.") || strings.Contains(cs2.Summary, "- platform") || strings.Contains(cs2.Summary, "- charts") {
		t.Errorf("only the need beyond the case's plans belongs in the summary:\n%s", cs2.Summary)
	}

	// Where the Architect doesn't run, every need is left to people.
	alone := agents.New(e.Pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true, Roles: []string{runs.RoleEngineer}}, Engineer: engineer.Config{Timeout: time.Hour}}, e.Queue, slog.Default())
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
