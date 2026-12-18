package architect_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/agents/agentstest"
	"zunft/internal/architect"
	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

func designInput() architect.DesignInput {
	ev := func(repo, quote string) []architect.DesignEvidence {
		return []architect.DesignEvidence{{Repo: repo, Path: "internal/webhooks/handler.go", Line: 12, Quote: quote, Note: "where webhooks come in"}}
	}
	return architect.DesignInput{
		Summary: "Webhooks are accepted unsigned. Verify them where they arrive.",
		Options: []architect.DesignOption{
			{Title: "Verify in billing-api", Approach: "Check the signature in the handler.", Pros: []string{"one place"}, Evidence: ev("demo", "func (h *Handler) Receive(")},
			{Title: "Verify in the gateway", Approach: "Check it before it reaches billing-api.", Evidence: ev("platform", "routes:")},
		},
		Recommended: 0,
		Risks:       []string{"Senders without a secret break."},
		Tickets: []architect.DesignTicket{
			{Title: "Verify webhook signatures", Repo: "demo", Description: "Check X-Signature against the secret.", Done: []string{"Unsigned webhooks get a 401"}},
			{Title: "Add the webhook secret to the chart", Repo: "platform", Description: "Mount the secret.", Done: []string{"The secret is in the pod's env"}},
		},
	}
}

// The Architect proposes a design with a quote Zunft doesn't find: it waits. An engineer asks for
// a change, then approves an option, and its tickets start in the case (D103).
func TestArchitectDesign(t *testing.T) {
	e := setup(t, 1_000_000)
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
	d, err := e.Architect.CreateDesign(ctx, e.User, architect.DesignCreate{RepoID: e.Repo.ID, Title: "Verify webhook signatures", Description: "Unsigned webhooks are accepted."})
	if err != nil || d.Status != enum.DesignDrafting || d.LatestRun == nil || d.LatestRun.Role != "architect" || d.CreatedBy != "Lena Hoffmann" {
		t.Fatalf("design = %+v, %v", d, err)
	}
	run, _, err := e.Runs.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if !b.ReadOnly || b.Base != "main" || len(b.Reads) != 1 {
		t.Errorf("briefing: read-only %v, base %s, reads %v", b.ReadOnly, b.Base, b.Reads)
	}
	for _, want := range []string{"Verify webhook signatures", "Unsigned webhooks are accepted.", "`zunft_submit_design`", "at most 3", "one ticket for each repository"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the Architect's prompt lacks %q", want)
		}
	}

	var invalid *core.ValidationError
	bad := designInput()
	bad.Options[1].Evidence[0].Repo = "elsewhere"
	bad.Tickets = nil
	if _, err := e.Architect.SubmitDesign(ctx, run, bad); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "repo must be one of demo, platform") || !strings.Contains(err.Error(), "1 to 6 tickets") {
		t.Errorf("a bad design: %v", err)
	}
	// Evidence and a ticket without a repository are in the design's; a path into a related
	// repository's checkout names it.
	loose := designInput()
	loose.Options[0].Evidence[0].Repo, loose.Options[0].Evidence[0].Path = "", "/home/agent/work/repo/internal/webhooks/handler.go"
	loose.Options[1].Evidence[0].Repo, loose.Options[1].Evidence[0].Path = "", "../neighbours/platform/internal/webhooks/handler.go"
	loose.Tickets[0].Repo = ""
	v, err := e.Architect.SubmitDesign(ctx, run, loose)
	if err == nil {
		got := [3]string{v.Options[0].Evidence[0].Repo + ":" + v.Options[0].Evidence[0].Path, v.Options[1].Evidence[0].Repo, v.Tickets[0].Repo}
		if got != [3]string{"demo:internal/webhooks/handler.go", "platform", "demo"} {
			t.Errorf("inferred = %v", got)
		}
	}
	if err != nil || v.Version != 1 || len(v.Options) != 2 || len(v.Tickets) != 2 {
		t.Fatalf("submit = %+v, %v", v, err)
	}
	if _, err := e.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	tc, err := e.Architect.DesignRunEnded(ctx, run)
	if err != nil || tc == nil || tc.Version.ID != v.ID || tc.Repos["platform"].ID != platform.ID {
		t.Fatalf("to check = %+v, %v", tc, err)
	}
	found := true
	tc.Version.Options[0].Evidence[0].Found = &found
	if err := e.Architect.ProposeDesign(ctx, v.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}
	if d, _ = e.Architect.Design(ctx, d.ID); d.Status != enum.DesignProposed || !d.Versions[0].Checked || d.Versions[0].Options[0].Evidence[0].Found == nil {
		t.Fatalf("proposed = %+v", d)
	}
	if n, _ := e.Architect.CountProposedDesigns(ctx); n != 1 {
		t.Errorf("proposed designs = %d", n)
	}

	// An engineer asks for a change: a new run gets the last version and the feedback.
	if _, err := e.Architect.ReviseDesign(ctx, e.User, d.ID, " "); !errors.As(err, &invalid) {
		t.Errorf("a revision without feedback: %v", err)
	}
	d, err = e.Architect.ReviseDesign(ctx, e.User, d.ID, "Keep the secret out of the gateway.")
	if err != nil || d.Status != enum.DesignDrafting || d.LatestRun.ID == run.ID || d.Versions[0].Feedback != "Keep the secret out of the gateway." || d.Versions[0].FeedbackBy != "Lena Hoffmann" {
		t.Fatalf("revise = %+v, %v", d, err)
	}
	run2, _, err := e.Runs.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = e.Runs.Briefing(ctx, run2)
	for _, want := range []string{"Your last version, and what to change", "Version 1: Webhooks are accepted unsigned.", "Keep the secret out of the gateway.", "Option 0 (recommended): Verify in billing-api"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the revision's prompt lacks %q", want)
		}
	}
	if _, err := e.Architect.SubmitDesign(ctx, run2, designInput()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(ctx, run2.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	tc, _ = e.Architect.DesignRunEnded(ctx, run2)
	if err := e.Architect.ProposeDesign(ctx, tc.Version.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}

	// Approving an option starts its tickets in the case, each in its repository.
	if _, err := e.Architect.ApproveDesign(ctx, e.User, d.ID, 5); !errors.As(err, &invalid) {
		t.Errorf("approving an option that isn't there: %v", err)
	}
	if _, err := e.Architect.ApproveDesign(ctx, e.User, d.ID, 1); !errors.As(err, &invalid) {
		t.Errorf("approving an option the tickets aren't for: %v", err)
	}
	d, err = e.Architect.ApproveDesign(ctx, e.User, d.ID, 0)
	if err != nil || d.Status != enum.DesignApproved || d.Chosen == nil || *d.Chosen != 0 || d.DecidedBy != "Lena Hoffmann" || len(d.Versions) != 2 {
		t.Fatalf("approve = %+v, %v", d, err)
	}
	if _, err := e.Architect.ApproveDesign(ctx, e.User, d.ID, 0); err == nil {
		t.Error("a design is approved once")
	}
	items, err := e.Engineer.ListWorkItems(ctx, 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("tickets = %d, %v", len(items), err)
	}
	for _, wi := range items {
		if wi.CaseID != d.CaseID || wi.LatestRun == nil || wi.LatestRun.Role != "engineer" {
			t.Errorf("ticket %q: case %s, run %+v", wi.Title, wi.CaseID, wi.LatestRun)
		}
		if wi.Title == "Add the webhook secret to the chart" && (wi.Repo.ID != platform.ID || !strings.Contains(wi.Description, "This task is 2 of 2") || !strings.Contains(wi.Description, "- The secret is in the pod's env")) {
			t.Errorf("the chart ticket: repo %s, description:\n%s", wi.Repo.Name, wi.Description)
		}
	}
}

// propose submits a design for the run, ends the run and lets Zunft "check" it: every quote
// found, or none.
func propose(t *testing.T, e *env, run runs.Run, in architect.DesignInput, found bool) {
	t.Helper()
	ctx := t.Context()
	if _, err := e.Architect.SubmitDesign(ctx, run, in); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	tc, err := e.Architect.DesignRunEnded(ctx, run)
	if err != nil || tc == nil {
		t.Fatalf("to check = %+v, %v", tc, err)
	}
	for i := range tc.Version.Options {
		for j := range tc.Version.Options[i].Evidence {
			tc.Version.Options[i].Evidence[j].Found = &found
		}
	}
	if err := e.Architect.ProposeDesign(ctx, tc.Version.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}
}

// oneRepo is a design for the test's own repository alone.
func oneRepo() architect.DesignInput {
	in := designInput()
	in.Options, in.Tickets = in.Options[:1], in.Tickets[:1]
	return in
}

// A design whose every quote Zunft found starts at once: nobody approves it, its ticket joins
// the case and the Engineer begins (D112). A version an engineer asked for waits for them all
// the same.
func TestGroundedDesignStarts(t *testing.T) {
	e := setup(t, 1_000_000)
	ctx := t.Context()
	d, err := e.Architect.CreateDesign(ctx, e.User, architect.DesignCreate{RepoID: e.Repo.ID, Title: "Verify webhook signatures"})
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.Runs.Start(ctx, d.LatestRun.ID)

	var invalid *core.ValidationError
	split := oneRepo()
	split.Tickets = append(split.Tickets, architect.DesignTicket{Title: "Run the tests", Repo: "demo", Description: "Run them.", Done: []string{"They pass"}})
	if _, err := e.Architect.SubmitDesign(ctx, run, split); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "one ticket per repository") {
		t.Errorf("two tickets in one repository: %v", err)
	}

	propose(t, e, run, oneRepo(), true)
	d, _ = e.Architect.Design(ctx, d.ID)
	if d.Status != enum.DesignApproved || d.DecidedBy != "" || d.Chosen == nil || *d.Chosen != 0 {
		t.Fatalf("a design with every quote found: %+v", d)
	}
	items, err := e.Engineer.ListWorkItems(ctx, 10)
	if err != nil || len(items) != 1 || items[0].CaseID != d.CaseID || items[0].LatestRun == nil || items[0].LatestRun.Role != "engineer" {
		t.Fatalf("its ticket: %+v, %v", items, err)
	}
	if n, _ := e.Architect.CountProposedDesigns(ctx); n != 0 {
		t.Errorf("designs waiting for an engineer = %d", n)
	}

	// One with a quote Zunft didn't find waits; the version the engineer then asks for waits
	// too, although every quote of it is found.
	d2, err := e.Architect.CreateDesign(ctx, e.User, architect.DesignCreate{RepoID: e.Repo.ID, Title: "Rotate the webhook secret"})
	if err != nil {
		t.Fatal(err)
	}
	run2, _, _ := e.Runs.Start(ctx, d2.LatestRun.ID)
	propose(t, e, run2, oneRepo(), false)
	if d2, _ = e.Architect.Design(ctx, d2.ID); d2.Status != enum.DesignProposed {
		t.Fatalf("a design with a quote not found: %s", d2.Status)
	}
	if d2, err = e.Architect.ReviseDesign(ctx, e.User, d2.ID, "Rotate it without downtime."); err != nil {
		t.Fatal(err)
	}
	run3, _, _ := e.Runs.Start(ctx, d2.LatestRun.ID)
	propose(t, e, run3, oneRepo(), true)
	if d2, _ = e.Architect.Design(ctx, d2.ID); d2.Status != enum.DesignProposed {
		t.Errorf("the version an engineer asked for: %s", d2.Status)
	}
}

// An Architect run without a design: the Architect gets one more try on its own; after a second
// one the Engineer starts from the task as it was asked, and the design is skipped (D112). A run
// a person stopped leaves the design failed, and trying again needs no feedback.
func TestArchitectFails(t *testing.T) {
	e := setup(t, 1_000_000)
	ctx := t.Context()
	d, err := e.Architect.CreateDesign(ctx, e.User, architect.DesignCreate{RepoID: e.Repo.ID, Title: "Plan the move", Description: "Move the stats package."})
	if err != nil {
		t.Fatal(err)
	}
	fail := func(id uuid.UUID) runs.Run {
		t.Helper()
		run, _, err := e.Runs.Start(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if run, err = e.Runs.Finish(ctx, run.ID, enum.RunFailed, "The agent ended without submitting its result."); err != nil {
			t.Fatal(err)
		}
		if tc, err := e.Architect.DesignRunEnded(ctx, run); err != nil || tc != nil {
			t.Fatalf("ended = %+v, %v", tc, err)
		}
		return run
	}
	first := fail(d.LatestRun.ID)
	if d, _ = e.Architect.Design(ctx, d.ID); d.Status != enum.DesignDrafting || d.LatestRun.ID == first.ID || d.LatestRun.Status != enum.RunQueued {
		t.Fatalf("after the first run without a design, the Architect tries again: %s, run %+v", d.Status, d.LatestRun)
	}
	// The same end handled twice, as a retried job would, starts nothing more.
	if _, err := e.Architect.DesignRunEnded(ctx, first); err != nil {
		t.Fatal(err)
	}
	if rs, _ := e.Architect.DesignRuns(ctx, d.ID); len(rs) != 2 {
		t.Fatalf("runs = %d", len(rs))
	}
	fail(d.LatestRun.ID)
	if d, _ = e.Architect.Design(ctx, d.ID); d.Status != enum.DesignSkipped {
		t.Fatalf("after the second: %s", d.Status)
	}
	items, err := e.Engineer.ListWorkItems(ctx, 10)
	if err != nil || len(items) != 1 || items[0].Title != "Plan the move" || items[0].Description != "Move the stats package." ||
		items[0].CaseID != d.CaseID || items[0].LatestRun == nil || items[0].LatestRun.Role != "engineer" {
		t.Fatalf("the Engineer starts from the task as asked: %+v, %v", items, err)
	}

	// A run a person cancels isn't tried again.
	d2, err := e.Architect.CreateDesign(ctx, e.User, architect.DesignCreate{RepoID: e.Repo.ID, Title: "Plan the next move"})
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := e.Runs.Cancel(ctx, e.User, d2.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Architect.DesignRunEnded(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	if d2, _ = e.Architect.Design(ctx, d2.ID); d2.Status != enum.DesignFailed {
		t.Fatalf("after a cancel: %s", d2.Status)
	}
	if d2, err = e.Architect.ReviseDesign(ctx, e.User, d2.ID, ""); err != nil || d2.Status != enum.DesignDrafting {
		t.Fatalf("again = %+v, %v", d2, err)
	}
}
