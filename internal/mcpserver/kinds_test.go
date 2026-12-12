package mcpserver

import (
	"testing"

	"zunft/internal/runs"
)

// Every kind of run has tools to submit its result with: a run without one could never finish.
func TestEveryKindHasResultTools(t *testing.T) {
	tools := (&runServer{}).resultTools()
	for _, k := range runs.Kinds() {
		if tools[k] == nil {
			t.Errorf("%s: no result tools", k)
		}
	}
	if len(tools) != len(runs.Kinds()) {
		t.Errorf("result tools for %d kinds, Zunft has %d", len(tools), len(runs.Kinds()))
	}
}
