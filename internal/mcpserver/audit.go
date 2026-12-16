package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/audit"
	"zunft/internal/modeljson"
	"zunft/internal/runs"
)

type reportFindingIn struct {
	Category    string               `json:"category" jsonschema:"One of security, reliability, performance, testing, maintainability, documentation, operations, configuration, dependencies, design"`
	Severity    string               `json:"severity" jsonschema:"high (fix now), medium (fix soon) or low"`
	Title       string               `json:"title" jsonschema:"What's wrong, in one line"`
	Explanation string               `json:"explanation" jsonschema:"Why it matters, with the evidence"`
	Fix         string               `json:"fix,omitempty" jsonschema:"What to change"`
	Path        string               `json:"path" jsonschema:"The file, from the repository's root, e.g. internal/ledger/client.go"`
	Line        modeljson.LineNumber `json:"line" jsonschema:"The line in that file that shows the problem"`
	Services    []string             `json:"services,omitempty" jsonschema:"The services it affects, if you know them"`
}

type resolveFindingIn struct {
	ID     string `json:"id" jsonschema:"The finding's ID from your briefing, e.g. 3f2a9c1d"`
	Reason string `json:"reason" jsonschema:"How you saw it fixed at this commit"`
}

type submitAuditIn struct {
	Note string `json:"note" jsonschema:"What you looked at, and what you didn't get to"`
}

func (s *runServer) addAuditTools(srv *mcp.Server) {
	addTool(srv, &mcp.Tool{
		Name:        "report_finding",
		Description: "Report one problem you found, with the file and line that shows it. Call it once per problem, as soon as you're sure; at most 20, the most important first. Errors say what to fix." + shownAsMarkdown,
	}, s.reportFinding)
	addTool(srv, &mcp.Tool{
		Name:        "resolve_finding",
		Description: "Mark an open finding from your briefing as fixed at this commit, saying how you saw it fixed.",
	}, s.resolveFinding)
	addTool(srv, &mcp.Tool{
		Name:        "submit_audit",
		Description: "Finish the audit, once you've reported every problem. Call it exactly once; it ends your task.",
	}, s.submitAudit)
}

func (s *runServer) reportFinding(ctx context.Context, req *mcp.CallToolRequest, in reportFindingIn) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	n, err := s.audit.ReportFinding(ctx, run, audit.AuditFinding{
		Category: in.Category, Severity: in.Severity, Title: in.Title, Explanation: in.Explanation, Fix: in.Fix,
		Path: in.Path, Line: int(in.Line), Services: in.Services,
	})
	if err == nil {
		out.Note = fmt.Sprintf("Finding %d recorded. Zunft checks its file and line when you've submitted the audit.", n)
	}
	s.record(ctx, run, "report_finding", in, out, err)
	return nil, out, userError(err)
}

func (s *runServer) resolveFinding(ctx context.Context, req *mcp.CallToolRequest, in resolveFindingIn) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	id, err := s.audit.ResolveFinding(ctx, run, in.ID, in.Reason)
	if err == nil {
		out.Note = "Finding " + id.String()[:8] + " will be marked resolved when you've submitted the audit."
	}
	s.record(ctx, run, "resolve_finding", in, out, err)
	return nil, out, userError(err)
}

func (s *runServer) submitAudit(ctx context.Context, req *mcp.CallToolRequest, in submitAuditIn) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	err = s.audit.SubmitAudit(ctx, run, in.Note)
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted the audit already; your task is done")
	}
	if err == nil {
		out.Note = "Audit submitted. Your task is done: stop now."
	}
	s.record(ctx, run, "submit_audit", in, out, err)
	return nil, out, userError(err)
}
