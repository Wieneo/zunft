package runs

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Every kind of run is described in full, by a role Zunft has, and every role has work to do.
func TestKindsAreComplete(t *testing.T) {
	if len(Kinds()) != len(kinds) {
		t.Errorf("Kinds() lists %d kinds, the table has %d", len(Kinds()), len(kinds))
	}
	roles := map[string]bool{}
	for _, r := range Roles {
		roles[r.ID] = false
	}
	for _, k := range Kinds() {
		info, ok := kinds[k]
		if !ok {
			t.Errorf("%s: not in the table", k)
			continue
		}
		if _, known := roles[info.role]; !known {
			t.Errorf("%s: its role %q isn't one of Roles", k, info.role)
		}
		roles[info.role] = true
		if roleTemplates.Lookup(info.prompt) == nil {
			t.Errorf("%s: no prompt template %q in roles/", k, info.prompt)
		}
		if !strings.Contains(info.reminder, "%[1]s") {
			t.Errorf("%s: its reminder doesn't name a tool to call", k)
		}
		if info.limits == nil {
			t.Errorf("%s: no limits", k)
		}
	}
	for role, used := range roles {
		if !used {
			t.Errorf("role %s has no kind of run", role)
		}
	}
}

// Every kind's work is registered when the service is made.
func TestEveryKindIsHandled(t *testing.T) {
	if missing := New(nil, Config{}, nil, nil).Unhandled(); len(missing) > 0 {
		t.Errorf("no package handles %v", missing)
	}
}

// The API names the same roles as Roles: the generated TypeScript types come from this tag.
func TestRunRoleEnum(t *testing.T) {
	f, _ := reflect.TypeFor[Run]().FieldByName("Role")
	enum := strings.Split(f.Tag.Get("enum"), ",")
	var ids []string
	for _, r := range Roles {
		ids = append(ids, r.ID)
	}
	slices.Sort(enum)
	slices.Sort(ids)
	if !slices.Equal(enum, ids) {
		t.Errorf("Run.Role's enum is %v, Roles are %v", enum, ids)
	}
}

// A run's kind follows from its role and what it's attached to.
func TestRunKind(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		run  Run
		want Kind
	}{
		{Run{Role: RoleIndexer}, KindSummary},
		{Run{Role: RoleAuditor}, KindAudit},
		{Run{Role: RoleAuditor, FindingCheckID: &id}, KindFindingCheck},
		{Run{Role: RoleCompactor}, KindCompaction},
		{Run{Role: RoleArchitect, DesignID: &id}, KindDesign},
		{Run{Role: RoleQA, ReviewRequestID: &id}, KindReview},
		{Run{Role: RoleQA, ReviewRequestID: &id, PartID: &id}, KindReview},
		{Run{Role: RoleQA, ChangeSetID: &id}, KindChangeReview},
		{Run{Role: RoleEngineer, WorkItemID: &id}, KindTicket},
		{Run{Role: RoleEngineer}, ""},
		{Run{Role: "sre"}, ""},
	} {
		if got := tc.run.Kind(); got != tc.want {
			t.Errorf("%+v: kind %q, want %q", tc.run, got, tc.want)
		}
		if tc.want != "" && tc.want.Role() != tc.run.Role {
			t.Errorf("%s is %s's work, the run is %s's", tc.want, tc.want.Role(), tc.run.Role)
		}
	}
}
