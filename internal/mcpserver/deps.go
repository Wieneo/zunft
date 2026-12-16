package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/dependencies"
	"zunft/internal/indexer"
	"zunft/internal/runs"
)

// request_dependencies (D99): runs have no internet; an agent asks Zunft to run a command that
// installs dependencies, with the dependency files it reads. It goes through on its own when the
// command was approved for the repository and the files are the base commit's; then the tool
// waits for the fetch. Otherwise a person decides whenever they get to it, and the tool returns
// at once: the agent goes on without, and an Engineer task continues in a new run afterwards.

type requestDepsIn struct {
	Command string           `json:"command"`
	Files   indexer.TextList `json:"files"`
	Reason  string           `json:"reason,omitempty"`
}

var requestDependenciesSchema = json.RawMessage(`{
	"type": "object",
	"required": ["command", "files"],
	"properties": {
		"command": {"type": "string", "description": "The command that installs the dependencies, run in the repository's root, e.g. go mod download, npm ci, uv sync --no-install-project, pip install -r requirements.txt."},
		"files": {"type": ["array", "string"], "items": {"type": "string"}, "description": "The dependency files the command reads, relative to the repository's root, e.g. [\"go.mod\", \"go.sum\"] or [\"package.json\", \"package-lock.json\"]. Only these go to the sandbox that runs it."},
		"reason": {"type": "string", "description": "What you need them for, for the engineer who may have to approve it."}
	}
}`)

type requestDepsOut struct {
	Status   string `json:"status"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Output   string `json:"output,omitempty"`
	Note     string `json:"note"`
}

const (
	// How long the tool waits for the worker's comparison with the base commit.
	dependencyCheckWait = 2 * time.Minute
	// How long it waits for a fetch that needs no person (the runner gives OpenCode a little longer).
	dependencyFetchWait = 40 * time.Minute
)

func (s *runServer) addDependencyTool(srv *mcp.Server) {
	addTool(srv, &mcp.Tool{
		Name: "request_dependencies",
		Description: "Your sandbox has no internet. When you need dependencies it lacks (modules, packages or tools to download), " +
			"ask Zunft to run the command that installs them: it runs in a separate sandbox with internet that holds only the files you name, " +
			"and what the command writes (in the repository and your home directory) is put into your sandbox. " +
			"It goes through at once when an engineer approved the command for this repository before and the files are unchanged; " +
			"otherwise an engineer has to approve it, which can take hours, and the tool says what to do meanwhile.",
		InputSchema: requestDependenciesSchema,
	}, s.requestDependencies)
}

func (s *runServer) requestDependencies(ctx context.Context, req *mcp.CallToolRequest, in requestDepsIn) (*mcp.CallToolResult, requestDepsOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, requestDepsOut{}, err
	}
	var out requestDepsOut
	d, err := s.deps.RequestDependencies(ctx, run, dependencies.DependencyInput{Command: in.Command, Paths: in.Files, Reason: in.Reason}, false)
	if err == nil {
		d, err = s.deps.WaitForDependencies(ctx, run, d.ID, func(d dependencies.DependencyRequest) bool {
			return d.Status != "files" && d.Status != "checking"
		}, dependencyCheckWait)
	}
	if err == nil && d.Automatic && !d.Final() {
		d, err = s.deps.WaitForDependencies(ctx, run, d.ID, dependencies.DependencyRequest.Final, dependencyFetchWait)
	}
	if err == nil {
		out = dependencyAnswer(run, d)
	}
	s.record(ctx, run, "request_dependencies", in, out, err)
	return nil, out, userError(err)
}

// dependencyAnswer tells the agent where its request stands and what to do now.
func dependencyAnswer(run runs.Run, d dependencies.DependencyRequest) requestDepsOut {
	out := requestDepsOut{Status: d.Status, ExitCode: d.ExitCode}
	if d.Status == "delivered" || d.Status == "ready" {
		out.Output = tailText(d.Output, 4000)
	}
	switch {
	case d.Status == "delivered" && d.ExitCode != nil && *d.ExitCode != 0:
		out.Note = fmt.Sprintf("The command ran with internet in a separate sandbox but ended with exit code %d; what it wrote is in your sandbox anyway. Read its output, fix the command or the files, and ask again.", *d.ExitCode)
	case d.Status == "delivered":
		out.Note = "Done. The command ran with internet in a separate sandbox, and what it wrote (in the repository and your home directory) is now in your sandbox. " +
			"New files it wrote into the repository that git doesn't ignore, except the files you named, are left out of commits (.git/info/exclude); git add -f adds one that belongs in your change."
	case d.Status == "waiting" && run.Kind() == runs.KindTicket:
		out.Note = "An engineer has to approve this (" + whyWaiting(d) + "), and that can take hours. Don't wait for it: finish what you can without it, commit, " +
			"and call submit_result with a summary that says where you are and what's left. Zunft keeps your change and continues the task in a new run once an engineer decided, " +
			"with the dependencies in your sandbox if they approved."
	case d.Status == "waiting":
		out.Note = "An engineer has to approve this (" + whyWaiting(d) + "), and that can take hours. Don't wait for it: carry on without it, and say in your result what you couldn't check because of it. " +
			"Once approved, later runs in this repository get it on their own."
	case d.Status == "ready" && !d.Automatic:
		out.Note = "An engineer approved it. Zunft continues the task in a new run with the dependencies in place: finish what you can, commit, and submit your result."
	case d.Status == "failed":
		out.Note = "It failed: " + d.Error
	case d.Status == "rejected":
		out.Note = "An engineer rejected it: " + d.DecisionReason + " Do without it."
	default:
		out.Note = "Still going (" + d.Status + "). Call request_dependencies again with the same arguments to keep waiting for it."
	}
	return out
}

func whyWaiting(d dependencies.DependencyRequest) string {
	if slices.ContainsFunc(d.Changes, func(c dependencies.FileChange) bool { return c.Change != "unchanged" }) {
		return "the files differ from the base commit"
	}
	return "the command is new for this repository"
}

func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
