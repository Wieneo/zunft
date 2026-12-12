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

func designInput() runs.DesignInput {
	ev := func(repo, quote string) []runs.DesignEvidence {
		return []runs.DesignEvidence{{Repo: repo, Path: "internal/webhooks/handler.go", Line: 12, Quote: quote, Note: "where webhooks come in"}}
	}
	return runs.DesignInput{
		Summary: "Webhooks are accepted unsigned. Verify them where they arrive.",
		Options: []runs.DesignOption{
			{Title: "Verify in billing-api", Approach: "Check the signature in the handler.", Pros: []string{"one place"}, Evidence: ev("demo", "func (h *Handler) Receive(")},
			{Title: "Verify in the gateway", Approach: "Check it before it reaches billing-api.", Evidence: ev("platform", "routes:")},
		},
		Recommended: 0,
		Risks:       []string{"Senders without a secret break."},
		Tickets: []runs.DesignTicket{
			{Title: "Verify webhook signatures", Repo: "demo", Description: "Check X-Signature against the secret.", Done: []string{"Unsigned webhooks get a 401"}},
			{Title: "Add the webhook secret to the chart", Repo: "platform", Description: "Mount the secret.", Done: []string{"The secret is in the pod's env"}, Also: []string{"demo"}},
		},
	}
}

// The Architect proposes a design; an engineer asks for a change, then approves an option, and
// its tickets start in the case (D103).
func TestArchitectDesign(t *testing.T) {
	e := setup(t, 1_000_000)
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
	d, err := e.svc.Runs.CreateDesign(ctx, e.user, runs.DesignCreate{RepoID: e.repo.ID, Title: "Verify webhook signatures", Description: "Unsigned webhooks are accepted."})
	if err != nil || d.Status != "drafting" || d.LatestRun == nil || d.LatestRun.Role != "architect" || d.CreatedBy != "Lena Hoffmann" {
		t.Fatalf("design = %+v, %v", d, err)
	}
	run, _, err := e.svc.Runs.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if !b.ReadOnly || b.Base != "main" || len(b.Reads) != 1 {
		t.Errorf("briefing: read-only %v, base %s, reads %v", b.ReadOnly, b.Base, b.Reads)
	}
	for _, want := range []string{"Verify webhook signatures", "Unsigned webhooks are accepted.", "`mcp__zunft__submit_design`", "1 to 3 ways", "1 to 6 tickets"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the Architect's prompt lacks %q", want)
		}
	}

	var invalid *core.ValidationError
	bad := designInput()
	bad.Options[1].Evidence[0].Repo = "elsewhere"
	bad.Tickets = nil
	if _, err := e.svc.Runs.SubmitDesign(ctx, run, bad); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "repo must be one of demo, platform") || !strings.Contains(err.Error(), "1 to 6 tickets") {
		t.Errorf("a bad design: %v", err)
	}
	// Evidence and a ticket without a repository are in the design's; a path into a related
	// repository's checkout names it.
	loose := designInput()
	loose.Options[0].Evidence[0].Repo, loose.Options[0].Evidence[0].Path = "", "/home/agent/work/repo/internal/webhooks/handler.go"
	loose.Options[1].Evidence[0].Repo, loose.Options[1].Evidence[0].Path = "", "../neighbours/platform/internal/webhooks/handler.go"
	loose.Tickets[0].Repo = ""
	v, err := e.svc.Runs.SubmitDesign(ctx, run, loose)
	if err == nil {
		got := [3]string{v.Options[0].Evidence[0].Repo + ":" + v.Options[0].Evidence[0].Path, v.Options[1].Evidence[0].Repo, v.Tickets[0].Repo}
		if got != [3]string{"demo:internal/webhooks/handler.go", "platform", "demo"} {
			t.Errorf("inferred = %v", got)
		}
	}
	if err != nil || v.Version != 1 || len(v.Options) != 2 || len(v.Tickets) != 2 {
		t.Fatalf("submit = %+v, %v", v, err)
	}
	if _, err := e.svc.Runs.Finish(ctx, run.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	tc, err := e.svc.Runs.DesignRunEnded(ctx, run)
	if err != nil || tc == nil || tc.Version.ID != v.ID || tc.Repos["platform"].ID != platform.ID {
		t.Fatalf("to check = %+v, %v", tc, err)
	}
	found := true
	tc.Version.Options[0].Evidence[0].Found = &found
	if err := e.svc.Runs.ProposeDesign(ctx, v.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}
	if d, _ = e.svc.Runs.Design(ctx, d.ID); d.Status != "proposed" || !d.Versions[0].Checked || d.Versions[0].Options[0].Evidence[0].Found == nil {
		t.Fatalf("proposed = %+v", d)
	}
	if n, _ := e.svc.Runs.CountProposedDesigns(ctx); n != 1 {
		t.Errorf("proposed designs = %d", n)
	}

	// An engineer asks for a change: a new run gets the last version and the feedback.
	if _, err := e.svc.Runs.ReviseDesign(ctx, e.user, d.ID, " "); !errors.As(err, &invalid) {
		t.Errorf("a revision without feedback: %v", err)
	}
	d, err = e.svc.Runs.ReviseDesign(ctx, e.user, d.ID, "Keep the secret out of the gateway.")
	if err != nil || d.Status != "drafting" || d.LatestRun.ID == run.ID || d.Versions[0].Feedback != "Keep the secret out of the gateway." || d.Versions[0].FeedbackBy != "Lena Hoffmann" {
		t.Fatalf("revise = %+v, %v", d, err)
	}
	run2, _, err := e.svc.Runs.Start(ctx, d.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = e.svc.Runs.Briefing(ctx, run2)
	for _, want := range []string{"Your last version, and what to change", "Version 1: Webhooks are accepted unsigned.", "Keep the secret out of the gateway.", "Option 0 (recommended): Verify in billing-api"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the revision's prompt lacks %q", want)
		}
	}
	if _, err := e.svc.Runs.SubmitDesign(ctx, run2, designInput()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.Finish(ctx, run2.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	tc, _ = e.svc.Runs.DesignRunEnded(ctx, run2)
	if err := e.svc.Runs.ProposeDesign(ctx, tc.Version.ID, tc.Version.Options); err != nil {
		t.Fatal(err)
	}

	// Approving an option starts its tickets in the case, each in its repository.
	if _, err := e.svc.Runs.ApproveDesign(ctx, e.user, d.ID, 5); !errors.As(err, &invalid) {
		t.Errorf("approving an option that isn't there: %v", err)
	}
	if _, err := e.svc.Runs.ApproveDesign(ctx, e.user, d.ID, 1); !errors.As(err, &invalid) {
		t.Errorf("approving an option the tickets aren't for: %v", err)
	}
	d, err = e.svc.Runs.ApproveDesign(ctx, e.user, d.ID, 0)
	if err != nil || d.Status != "approved" || d.Chosen == nil || *d.Chosen != 0 || d.DecidedBy != "Lena Hoffmann" || len(d.Versions) != 2 {
		t.Fatalf("approve = %+v, %v", d, err)
	}
	if _, err := e.svc.Runs.ApproveDesign(ctx, e.user, d.ID, 0); err == nil {
		t.Error("a design is approved once")
	}
	items, err := e.svc.Runs.ListWorkItems(ctx, 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("tickets = %d, %v", len(items), err)
	}
	for _, wi := range items {
		if wi.CaseID != d.CaseID || wi.LatestRun == nil || wi.LatestRun.Role != "engineer" {
			t.Errorf("ticket %q: case %s, run %+v", wi.Title, wi.CaseID, wi.LatestRun)
		}
		if wi.Title == "Add the webhook secret to the chart" && (wi.Repo.ID != platform.ID || !strings.Contains(wi.Description, "This ticket is 2 of 2") || !strings.Contains(wi.Description, "- The secret is in the pod's env")) {
			t.Errorf("the chart ticket: repo %s, description:\n%s", wi.Repo.Name, wi.Description)
		}
	}
}

// An Architect run without a design leaves the design failed; trying again needs no feedback.
func TestArchitectFails(t *testing.T) {
	e := setup(t, 1_000_000)
	ctx := t.Context()
	d, err := e.svc.Runs.CreateDesign(ctx, e.user, runs.DesignCreate{RepoID: e.repo.ID, Title: "Plan the move"})
	if err != nil {
		t.Fatal(err)
	}
	run, _, _ := e.svc.Runs.Start(ctx, d.LatestRun.ID)
	if _, err := e.svc.Runs.Finish(ctx, run.ID, "failed", "The agent ended without submitting its result."); err != nil {
		t.Fatal(err)
	}
	if tc, err := e.svc.Runs.DesignRunEnded(ctx, run); err != nil || tc != nil {
		t.Fatalf("ended = %+v, %v", tc, err)
	}
	if d, _ = e.svc.Runs.Design(ctx, d.ID); d.Status != "failed" {
		t.Fatalf("status = %s", d.Status)
	}
	if d, err = e.svc.Runs.ReviseDesign(ctx, e.user, d.ID, ""); err != nil || d.Status != "drafting" {
		t.Fatalf("again = %+v, %v", d, err)
	}
}
