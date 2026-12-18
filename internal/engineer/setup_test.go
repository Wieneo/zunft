package engineer_test

import (
	"testing"

	"zunft/internal/agents"
	"zunft/internal/agents/agentstest"
)

// env is the shared test setup; a test file adds the steps only it needs as methods.
type env struct{ *agentstest.Env }

func setup(t *testing.T, budget int) *env {
	t.Helper()
	return &env{agentstest.Setup(t, budget)}
}

// setupWith is setup with the configuration changed first.
func setupWith(t *testing.T, budget int, change func(*agents.Config)) *env {
	t.Helper()
	return &env{agentstest.SetupWith(t, budget, change)}
}
