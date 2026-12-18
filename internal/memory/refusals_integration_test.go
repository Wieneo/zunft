package memory_test

import (
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/memory"
)

// A confirmed shared memory an agent disputes keeps serving until an engineer decides: an ack
// replaces it with the correction or retires it, a rejection leaves it as it was.
func TestRefuseAndDecide(t *testing.T) {
	e := setup(t, time.Hour)
	agent := core.Actor{Kind: "agent", ID: "run-1", Name: "auditor run"}

	// A confirmed shared entry to dispute.
	s := e.propose(e.lena, memory.Repo, "billing-api", "billing-api's integration tests need the ledger stub running")
	if _, err := e.m.Confirm(t.Context(), e.jonas, s.ID); err != nil {
		t.Fatal(err)
	}

	// The dispute is open, and the entry keeps serving while it is.
	r, err := e.m.Refuse(t.Context(), agent, s.ID, "The ledger stub is needed only for the smoke tests, not the integration ones", "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "open" || r.Memory == nil || r.Memory.Content == "" {
		t.Fatalf("refusal = %+v", r)
	}
	if got := e.search(e.mira, "ledger stub"); len(got) != 1 {
		t.Fatalf("a disputed entry keeps serving until decided, got %d hits", len(got))
	}
	if open, err := e.m.ListOpenRefusals(t.Context(), 10); err != nil || len(open) != 1 {
		t.Fatalf("one open refusal, got %d (err %v)", len(open), err)
	}

	// One open refusal per entry: a second dispute is refused.
	other := core.Actor{Kind: "agent", ID: "run-2", Name: "engineer run"}
	if _, err := e.m.Refuse(t.Context(), other, s.ID, "It's the unit tests, not the integration ones", ""); err == nil {
		t.Error("a second dispute of the same memory must be refused")
	}

	// Acking without a correction retires the entry.
	if _, err := e.m.DecideRefusal(t.Context(), e.mira, r.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.search(e.mira, "ledger stub"); len(got) != 0 {
		t.Errorf("an acked refusal without a correction retires the entry, got %d hits", len(got))
	}
	if n, _ := e.m.CountOpenRefusals(t.Context()); n != 0 {
		t.Errorf("no open refusals after the decision, got %d", n)
	}
}

func TestRefuseCorrectionReplacesTheEntry(t *testing.T) {
	e := setup(t, time.Hour)
	agent := core.Actor{Kind: "agent", ID: "run-3", Name: "engineer run"}

	s := e.propose(e.lena, memory.Team, "", "Every user-visible change goes behind a feature flag called featureX")
	if _, err := e.m.Confirm(t.Context(), e.jonas, s.ID); err != nil {
		t.Fatal(err)
	}

	r, err := e.m.Refuse(t.Context(), agent, s.ID, "The old flag name was retired in the frontend rework", "Every user-visible change goes behind a feature flag")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.DecideRefusal(t.Context(), e.mira, r.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	got := e.search(e.mira, "feature flag")
	if len(got) != 1 || got[0].Content != "Every user-visible change goes behind a feature flag" {
		t.Errorf("an ack with a correction replaces the entry and keeps it confirmed, got %+v", got)
	}
}

func TestRejectingARefusalKeepsTheEntry(t *testing.T) {
	e := setup(t, time.Hour)
	agent := core.Actor{Kind: "agent", ID: "run-4", Name: "qa run"}

	s := e.propose(e.mira, memory.Repo, "billing-api", "billing-api's integration tests need the ledger stub running")
	if _, err := e.m.Confirm(t.Context(), e.jonas, s.ID); err != nil {
		t.Fatal(err)
	}

	r, err := e.m.Refuse(t.Context(), agent, s.ID, "The stub is started by the test suite itself", "billing-api's integration tests start the ledger stub themselves")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.DecideRefusal(t.Context(), e.lena, r.ID, false, "The suite doesn't start it; a fixture in the dev compose file does"); err != nil {
		t.Fatal(err)
	}
	if got := e.search(e.mira, "ledger stub"); len(got) != 1 || got[0].Content != "billing-api's integration tests need the ledger stub running" {
		t.Errorf("a rejected refusal leaves the entry as it was, got %+v", got)
	}
	if n, _ := e.m.CountOpenRefusals(t.Context()); n != 0 {
		t.Errorf("the refused refusal is closed, got %d open", n)
	}
}

// Refusing anything but a confirmed shared entry fails; a rejection without a reason fails.
func TestRefuseOnlyConfirmedShared(t *testing.T) {
	e := setup(t, time.Hour)
	agent := core.Actor{Kind: "agent", ID: "run-5", Name: "engineer run"}

	p := e.propose(e.lena, memory.Personal, "", "my private note")
	if _, err := e.m.Refuse(t.Context(), agent, p.ID, "It's wrong", ""); err == nil {
		t.Error("a personal entry must not be refutable by an agent")
	}
	prop := e.propose(e.lena, memory.Team, "", "a proposal not yet confirmed")
	if _, err := e.m.Refuse(t.Context(), agent, prop.ID, "It's wrong", ""); err == nil {
		t.Error("a proposed entry must not be refutable; it already waits for review")
	}
	s := e.propose(e.lena, memory.Team, "", "a confirmed convention")
	if _, err := e.m.Confirm(t.Context(), e.mira, s.ID); err != nil {
		t.Fatal(err)
	}
	r, err := e.m.Refuse(t.Context(), agent, s.ID, "It's outdated", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.DecideRefusal(t.Context(), e.jonas, r.ID, false, ""); err == nil {
		t.Error("rejecting a refusal needs a reason")
	}
}

// Outstanding counts a run's proposals and refusals that wait for a decision.
func TestOutstandingCountsProposalsAndRefusals(t *testing.T) {
	e := setup(t, time.Hour)
	agent := core.Actor{Kind: "agent", ID: "run-6", Name: "indexer run"}

	if n, _ := e.m.Outstanding(t.Context(), agent); n != 0 {
		t.Fatalf("a fresh run has nothing outstanding, got %d", n)
	}
	got, err := e.m.Propose(t.Context(), agent, nil, memory.ProposeInput{Text: "a durable fact", Scope: memory.Repo, ScopeRef: "billing-api"})
	if err != nil || len(got) != 1 {
		t.Fatal(err)
	}
	if n, _ := e.m.Outstanding(t.Context(), agent); n != 1 {
		t.Errorf("one proposed fact outstanding, got %d", n)
	}

	s := e.propose(e.lena, memory.Team, "", "an old convention nobody disputes")
	if _, err := e.m.Confirm(t.Context(), e.mira, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Refuse(t.Context(), agent, s.ID, "This convention was dropped", ""); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.m.Outstanding(t.Context(), agent); n != 2 {
		t.Errorf("proposal and refusal both count, got %d", n)
	}
	if other, _ := e.m.Outstanding(t.Context(), core.Actor{Kind: "agent", ID: "run-7"}); other != 0 {
		t.Errorf("another run's outstanding must be 0, got %d", other)
	}
}
