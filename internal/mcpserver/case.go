package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/cases"
	"zunft/internal/core"
)

type caseIn struct {
	Case string `json:"case" jsonschema:"A case's id, or its first 8 characters, as in a case link or an open-case answer"`
}

type caseOut struct {
	Case *cases.Case `json:"case,omitempty"`
}

// addCaseTools offers a case's current state to runs and laptop tools: where it stands, what it
// waits for, and its tickets' and reviews' own standings, as the case's page shows.
func addCaseTools(srv *mcp.Server, src *Sources, record func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error) {
	if src == nil || src.Cases == nil {
		return
	}
	addTool(srv, &mcp.Tool{
		Name:        "get_case",
		Description: "Read a case's current state — column, status, stage summaries, tickets — name it by id or first 8 characters; get_briefing can't take a case.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in caseIn) (*mcp.CallToolResult, caseOut, error) {
		c, err := src.Cases.Find(ctx, in.Case)
		switch {
		case errors.Is(err, core.ErrNotFound):
			err = errors.New("no such case")
		}
		out := caseOut{}
		if err == nil {
			out.Case = &c
		}
		if rerr := record(ctx, req, "get_case", in, out, err); rerr != nil {
			return nil, caseOut{}, rerr
		}
		return nil, out, userError(err)
	})
}
