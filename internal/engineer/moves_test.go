package engineer

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/enum"
)

// Every status a change set can have either goes on or ends it, and the ends are the ones the
// rest of Zunft relies on: a status added to the database belongs in the table or here.
func TestChangeSetMoves(t *testing.T) {
	ends := []enum.ChangeSetStatus{
		enum.ChangeSetRejected, enum.ChangeSetRevised, enum.ChangeSetEmpty, enum.ChangeSetMissing, enum.ChangeSetContinued,
	}
	all := changeSetStatuses(t)
	for _, s := range all {
		_, goesOn := changeSetMoves[s]
		if goesOn == slices.Contains(ends, s) {
			t.Errorf("%s: goes on = %v, ends = %v", s, goesOn, !goesOn)
		}
	}
	// A ready change set is the outbox's from there, and nothing of Zunft's moves it on. Only a
	// person does, who sends the task back with their input before the change is pushed (D136).
	if tos := changeSetMoves[enum.ChangeSetReady]; !slices.Equal(tos, []enum.ChangeSetStatus{enum.ChangeSetContinued}) {
		t.Errorf("ready goes to %v, want only to continued", tos)
	}
	ends = append(ends, enum.ChangeSetReady)
	reached := map[enum.ChangeSetStatus]bool{}
	for from, tos := range changeSetMoves {
		if !slices.Contains(all, from) {
			t.Errorf("%s isn't a change set's status", from)
		}
		for _, to := range tos {
			if !slices.Contains(all, to) || to == from {
				t.Errorf("%s → %s isn't a move", from, to)
			}
			reached[to] = true
		}
	}
	for _, s := range ends {
		if !reached[s] {
			t.Errorf("nothing leads to %s", s)
		}
	}
}

func TestMoveChangeSetRefusesOtherMoves(t *testing.T) {
	// Refused before the database is asked, so none is needed.
	for _, m := range [][2]enum.ChangeSetStatus{
		{enum.ChangeSetReady, enum.ChangeSetPending},
		{enum.ChangeSetPending, enum.ChangeSetReady},
		{enum.ChangeSetRejected, enum.ChangeSetChecking},
		{enum.ChangeSetQuestion, enum.ChangeSetChecking},
	} {
		if _, err := moveChangeSet(t.Context(), nil, uuid.New(), m[0], m[1]); err == nil {
			t.Errorf("%s → %s was allowed", m[0], m[1])
		}
	}
}

// MoveChangeSet is the one statement that changes a change set's status; a new change set gets
// its first one from InsertChangeSet. Another statement that set it would go around the table.
func TestOnlyMoveChangeSetChangesTheStatus(t *testing.T) {
	files, err := filepath.Glob("../db/queries/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no queries found: %v", err)
	}
	setsStatus := regexp.MustCompile(`(?is)UPDATE\s+change_sets\b.*?\bSET\b(.*?)(\bWHERE\b|\bRETURNING\b|;)`)
	status := regexp.MustCompile(`(?i)(^|[\s,])status\s*=`)
	seen := false
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range strings.Split(string(raw), "-- name: ")[1:] {
			name := strings.Fields(stmt)[0]
			m := setsStatus.FindStringSubmatch(stmt)
			if m == nil || !status.MatchString(m[1]) {
				continue
			}
			if name != "MoveChangeSet" {
				t.Errorf("%s: %s sets a change set's status; only MoveChangeSet does", filepath.Base(f), name)
			}
			seen = true
		}
	}
	if !seen {
		t.Error("MoveChangeSet wasn't found: the test reads the wrong statements")
	}
}

// changeSetStatuses reads every ChangeSetStatus from enum's source, so a new one is checked
// without being listed here.
func changeSetStatuses(t *testing.T) []enum.ChangeSetStatus {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../enum/enum.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []enum.ChangeSetStatus
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if typ, ok := v.Type.(*ast.Ident); ok && typ.Name == "ChangeSetStatus" {
			val, err := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, enum.ChangeSetStatus(val))
		}
		return true
	})
	if len(out) == 0 {
		t.Fatal("no change set statuses found")
	}
	return out
}
