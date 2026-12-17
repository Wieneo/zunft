package mcpserver

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/dependencies"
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

// The submit tool the kinds table names for a kind is a tool its runs have: the runner calls it
// by that name when an agent wrote its result out instead of calling the tool (D115).
func TestSubmitToolsExist(t *testing.T) {
	ctx := t.Context()
	tools := (&runServer{}).resultTools()
	for _, k := range runs.Kinds() {
		srv := mcp.NewServer(&mcp.Implementation{Name: "zunft", Version: "test"}, nil)
		tools[k](srv)
		clientSide, serverSide := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(ctx, serverSide, nil); err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, clientSide, nil)
		if err != nil {
			t.Fatal(err)
		}
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range list.Tools {
			names = append(names, tool.Name)
		}
		if !slices.Contains(names, k.SubmitTool()) {
			t.Errorf("%s: its submit tool %q isn't among its tools %v", k, k.SubmitTool(), names)
		}
		_ = session.Close()
	}
}

// The tools whose texts people read in the UI say that those are rendered as Markdown (D121):
// the UI would otherwise turn an unquoted __init__ or *.go into bold or italic text.
func TestToolsForPeopleSayMarkdown(t *testing.T) {
	ctx := t.Context()
	s := &runServer{deps: &dependencies.Service{}}
	srv := mcp.NewServer(&mcp.Implementation{Name: "zunft", Version: "test"}, nil)
	for _, add := range s.resultTools() {
		add(srv)
	}
	s.addDependencyTool(srv)
	clientSide, serverSide := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	says := map[string]bool{}
	for _, tool := range list.Tools {
		says[tool.Name] = strings.HasSuffix(tool.Description, shownAsMarkdown)
	}
	for _, name := range []string{"submit_result", "submit_review", "submit_design", "submit_check", "report_finding", "request_dependencies"} {
		if !says[name] {
			t.Errorf("%s doesn't say its texts are rendered as Markdown", name)
		}
	}
}
