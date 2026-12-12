package dependencies_test

import (
	"testing"

	"zunft/internal/agents/agentstest"
)

// env is the shared test setup; a test file adds the steps only it needs as methods.
type env struct{ *agentstest.Env }

func setup(t *testing.T, budget int) *env {
	t.Helper()
	return &env{agentstest.Setup(t, budget)}
}
