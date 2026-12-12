package main

import (
	"testing"

	"zunft/internal/runs"
)

// Every role's model calls have a priority: one without would rank as the most urgent.
func TestEveryRoleHasAPriority(t *testing.T) {
	for _, r := range runs.Roles {
		if _, ok := rolePriorities[r.ID]; !ok {
			t.Errorf("%s: no priority for its model calls", r.ID)
		}
	}
	if len(rolePriorities) != len(runs.Roles) {
		t.Errorf("priorities for %d roles, Zunft has %d", len(rolePriorities), len(runs.Roles))
	}
}
