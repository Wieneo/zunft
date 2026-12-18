package enum_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"zunft/internal/testdb"
)

// columns says which column each type names the values of.
var columns = map[string]string{
	"RunStatus":          "runs.status",
	"RunReason":          "runs.reason",
	"ChangeSetStatus":    "change_sets.status",
	"OutboxStatus":       "outbox_items.status",
	"OutboxKind":         "outbox_items.kind",
	"CaseStatus":         "cases.status",
	"CaseKind":           "cases.kind",
	"DesignStatus":       "designs.status",
	"SplitStatus":        "review_splits.status",
	"PartStatus":         "review_parts.status",
	"PartKind":           "review_parts.kind",
	"PullState":          "pull_requests.state",
	"CheckStatus":        "pull_request_checks.status",
	"FindingStatus":      "findings.status",
	"FindingCheckStatus": "finding_checks.status",
	"DependencyStatus":   "dependency_requests.status",
}

// Each type's constants are exactly the values its column's CHECK constraint allows: a value
// added to one and not the other fails here instead of at the first row that carries it.
func TestConstantsMatchTheDatabase(t *testing.T) {
	consts := constants(t)
	for typ := range consts {
		if columns[typ] == "" {
			t.Errorf("type %s names no column in this test", typ)
		}
	}
	pool := testdb.New(t)
	quoted := regexp.MustCompile(`'([^']*)'`)
	for typ, column := range columns {
		table, col, _ := strings.Cut(column, ".")
		rows, err := pool.Query(t.Context(), `
			SELECT pg_get_constraintdef(c.oid) FROM pg_constraint c JOIN pg_class r ON r.oid = c.conrelid
			WHERE r.relname = $1 AND c.contype = 'c'`, table)
		if err != nil {
			t.Fatal(err)
		}
		var allowed []string
		for rows.Next() {
			var def string
			if err := rows.Scan(&def); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(def, "("+col+" = ANY") {
				continue
			}
			for _, m := range quoted.FindAllStringSubmatch(def, -1) {
				allowed = append(allowed, m[1])
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		got := slices.Clone(consts[typ])
		slices.Sort(got)
		slices.Sort(allowed)
		if len(got) == 0 || !slices.Equal(got, allowed) {
			t.Errorf("%s has %v, %s allows %v", typ, got, column, allowed)
		}
	}
}

// constants reads the package's constants by type from its source, so a new one is compared
// without being listed here.
func constants(t *testing.T) map[string][]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "enum.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			v := s.(*ast.ValueSpec)
			typ, ok := v.Type.(*ast.Ident)
			if !ok || len(v.Values) != 1 {
				t.Fatalf("constant %s: each constant names its type and its value", v.Names[0].Name)
			}
			lit, ok := v.Values[0].(*ast.BasicLit)
			if !ok {
				t.Fatalf("constant %s isn't a string", v.Names[0].Name)
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			out[typ.Name] = append(out[typ.Name], val)
		}
	}
	return out
}
