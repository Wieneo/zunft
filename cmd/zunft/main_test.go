package main

import (
	"reflect"
	"testing"
	"time"

	"zunft/internal/config"
	"zunft/internal/runs"
)

// Every setting an agent's package declares is set from the configuration: a new one that
// nothing fills in would be zero in every deployment without anyone noticing.
func TestEveryAgentSettingIsConfigured(t *testing.T) {
	got := agentsConfig(config.Config{
		RunBackend: "docker", RunTokenBudget: 1, GitAuthorName: "Zunft", GitAuthorEmail: "zunft@localhost", AllowLocalRepos: true,
		LLMModel: "model", RunContextWindow: 2, RunReasoningEffort: "low", RunRoles: []string{runs.RoleQA},
		SummaryTokenBudget: 3, SummaryTimeout: 4 * time.Minute, SummaryParallel: 5,
		AuditTokenBudget: 6, AuditTimeout: 7 * time.Minute, AuditParallel: 8,
		CompactorTokenBudget: 9, CompactorTimeout: 10 * time.Minute, CompactorParallel: 11,
		RunArchitectTimeout: 12 * time.Minute, RunEngineerTimeout: 13 * time.Minute, QABeforeAck: true, ChangeSetMaxMB: 14,
		RunQATimeout: 15 * time.Minute, ReviewOCR: true, ReviewPartTokens: 16, ReviewMaxParts: 17, ReviewParallel: 18, ReviewTokenBudget: 19,
	})
	// Set where the agents are made: QA's time limit, for QA's review of one of Zunft's changes.
	elsewhere := map[string]bool{"Engineer.ReviewTimeout": true}
	v := reflect.ValueOf(got)
	for i := range v.NumField() {
		agent, settings := v.Type().Field(i).Name, v.Field(i)
		for j := range settings.NumField() {
			name := agent + "." + settings.Type().Field(j).Name
			if settings.Field(j).IsZero() != elsewhere[name] {
				t.Errorf("%s: set %v, want %v", name, !settings.Field(j).IsZero(), !elsewhere[name])
			}
		}
	}
	if got.Engineer.MaxChangeSetBytes != 14<<20 {
		t.Errorf("the largest change set: %d bytes, want 14 MB", got.Engineer.MaxChangeSetBytes)
	}
	if got.Indexer.Timeout != 4*time.Minute || got.Audit.Timeout != 7*time.Minute || got.Compactor.Timeout != 10*time.Minute ||
		got.Architect.Timeout != 12*time.Minute || got.Engineer.Timeout != 13*time.Minute || got.QA.Timeout != 15*time.Minute {
		t.Errorf("an agent has another's time limit: %+v", got)
	}
	if got.QA.PartTokens != 16 || got.QA.MaxParts != 17 || got.QA.Parallel != 18 || got.QA.SplitTokenBudget != 19 {
		t.Errorf("the limits of a review in parts: %+v", got.QA)
	}
	if got.Indexer.TokenBudget != 3 || got.Indexer.Parallel != 5 || got.Audit.TokenBudget != 6 || got.Audit.Parallel != 8 ||
		got.Compactor.TokenBudget != 9 || got.Compactor.Parallel != 11 {
		t.Errorf("an agent has another's budget or parallelism: %+v", got)
	}
}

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
