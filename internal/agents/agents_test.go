package agents_test

import (
	"testing"

	"zunft/internal/agents"
	"zunft/internal/runs"
)

// Every kind of run has a package that does its work: a run of a kind without one could not
// be briefed.
func TestEveryKindIsHandled(t *testing.T) {
	if missing := agents.New(nil, runs.Config{}, nil, nil).Runs.Unhandled(); len(missing) > 0 {
		t.Errorf("no package handles %v", missing)
	}
}
