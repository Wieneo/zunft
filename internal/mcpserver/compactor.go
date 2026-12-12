package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/compactor"
	"zunft/internal/modeljson"
	"zunft/internal/runs"
)

type judgeFindingIn struct {
	Finding string               `json:"finding" jsonschema:"The finding's ID from your briefing, e.g. 3f2a9c1d"`
	Verdict string               `json:"verdict" jsonschema:"elsewhere (a related repository handles it), holds (none does) or unsure (you couldn't tell)"`
	Reason  string               `json:"reason" jsonschema:"What you saw, for an engineer, in a sentence or two"`
	Repo    string               `json:"repo,omitempty" jsonschema:"For elsewhere: the related repository that handles it, as your briefing names it"`
	Path    string               `json:"path,omitempty" jsonschema:"For elsewhere: the file in that repository, from its root"`
	Line    modeljson.LineNumber `json:"line,omitempty" jsonschema:"For elsewhere: the line in that file that shows it's handled"`
}

type submitCompactionIn struct {
	Note string `json:"note" jsonschema:"Which repositories you read, and what you couldn't check"`
}

// addCompactorTools: the Compactor's judgements (D90).
func (s *runServer) addCompactorTools(srv *mcp.Server) {
	addTool(srv, &mcp.Tool{
		Name:        "judge_finding",
		Description: "Judge one finding from your briefing against the related repositories: elsewhere (with the repository, file and line that handle it), holds, or unsure. Call it once per finding; a second call replaces the first. Errors say what to fix.",
	}, s.judgeFinding)
	addTool(srv, &mcp.Tool{
		Name:        "submit_compaction",
		Description: "Finish the check, once you've judged every finding you could. Call it exactly once; it ends your task.",
	}, s.submitCompaction)
}

func (s *runServer) judgeFinding(ctx context.Context, req *mcp.CallToolRequest, in judgeFindingIn) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	j, err := s.compactor.JudgeFinding(ctx, run, compactor.Judged{Verdict: in.Verdict, Reason: in.Reason, Repo: in.Repo, Path: in.Path, Line: int(in.Line)}, in.Finding)
	if err == nil {
		out.Note = fmt.Sprintf("Judgement of %s recorded: %s.", j.Finding.String()[:8], j.Verdict)
		if j.Verdict == "elsewhere" {
			out.Note += " Zunft checks the file and line when you've submitted the check."
		}
	}
	s.record(ctx, run, "judge_finding", in, out, err)
	return nil, out, userError(err)
}

func (s *runServer) submitCompaction(ctx context.Context, req *mcp.CallToolRequest, in submitCompactionIn) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	err = s.compactor.SubmitCompaction(ctx, run, in.Note)
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted the check already; your task is done")
	}
	if err == nil {
		out.Note = "Check submitted. Your task is done: stop now."
	}
	s.record(ctx, run, "submit_compaction", in, out, err)
	return nil, out, userError(err)
}
