package dependencies_test

import (
	"testing"

	"zunft/internal/agents/agentstest"
	"zunft/internal/runs"
)

// env is the shared test setup; a test file adds the steps only it needs as methods.
type env struct{ *agentstest.Env }

func setup(t *testing.T, budget int) *env {
	t.Helper()
	return &env{agentstest.Setup(t, budget)}
}

// setupWith is setup with the configuration changed first.
func setupWith(t *testing.T, budget int, change func(*runs.Config)) *env {
	t.Helper()
	return &env{agentstest.SetupWith(t, budget, change)}
}
