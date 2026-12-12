package worker

import (
	"testing"

	"zunft/internal/runs"
)

// Every kind of run has an entry for what follows its end, even if that's nothing: a kind left
// out would have its results never recorded.
func TestEveryKindHasFollowUps(t *testing.T) {
	steps := (&runEndedWorker{}).followUps()
	for _, k := range runs.Kinds() {
		if _, ok := steps[k]; !ok {
			t.Errorf("%s: nothing says what follows its end", k)
		}
	}
	if len(steps) != len(runs.Kinds()) {
		t.Errorf("follow-ups for %d kinds, Zunft has %d", len(steps), len(runs.Kinds()))
	}
}
