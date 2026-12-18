package agents_test

import (
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/compactor"
	"zunft/internal/engineer"
	"zunft/internal/indexer"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// Every kind of run has a package that does its work: a run of a kind without one could not
// be briefed.
func TestEveryKindIsHandled(t *testing.T) {
	if missing := agents.New(nil, agents.Config{}, nil, nil).Runs.Unhandled(); len(missing) > 0 {
		t.Errorf("no package handles %v", missing)
	}
}

// Each agent's package gives its kinds of run their limits from its own settings: every kind
// gets its agent's working time, and a budget of its own where the agent has one.
func TestEveryKindHasItsAgentsLimits(t *testing.T) {
	rs := agents.New(nil, agents.Config{
		Runs:      runs.Config{TokenBudget: 1000},
		Indexer:   indexer.Config{TokenBudget: 2000, Timeout: 1 * time.Minute},
		Audit:     audit.Config{TokenBudget: 3000, Timeout: 2 * time.Minute},
		Compactor: compactor.Config{TokenBudget: 4000, Timeout: 3 * time.Minute},
		Architect: architect.Config{Timeout: 4 * time.Minute},
		Engineer:  engineer.Config{Timeout: 5 * time.Minute},
		QA:        qa.Config{Timeout: 6 * time.Minute},
	}, nil, nil).Runs
	type limits struct {
		tokens int
		work   time.Duration
	}
	want := map[runs.Kind]limits{
		runs.KindSummary:      {2000, 1 * time.Minute},
		runs.KindAudit:        {3000, 2 * time.Minute},
		runs.KindFindingCheck: {1000, 2 * time.Minute},
		runs.KindCompaction:   {4000, 3 * time.Minute},
		runs.KindDesign:       {1000, 4 * time.Minute},
		runs.KindTicket:       {1000, 5 * time.Minute},
		// QA's review of one of Zunft's own changes is the Engineer's package's kind, with QA's time.
		runs.KindChangeReview: {1000, 6 * time.Minute},
		runs.KindReview:       {1000, 6 * time.Minute},
	}
	for _, k := range runs.Kinds() {
		tokens, work := rs.Limits(k)
		if got := (limits{tokens, work}); got != want[k] {
			t.Errorf("%s: %+v, want %+v", k, got, want[k])
		}
	}
	// A budget of its own is optional: without one, a run gets what every run gets.
	bare := agents.New(nil, agents.Config{Runs: runs.Config{TokenBudget: 1000}}, nil, nil).Runs
	if tokens, _ := bare.Limits(runs.KindSummary); tokens != 1000 {
		t.Errorf("a summary without a budget of its own: %d tokens", tokens)
	}
}
