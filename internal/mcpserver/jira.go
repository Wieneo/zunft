package mcpserver

import (
	"context"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/core"
	"zunft/internal/jira"
)

type searchJiraIn struct {
	Query string `json:"query" jsonschema:"What you're looking for, e.g. ledger timeouts or invoice rounding; or an issue's key"`
}

type searchJiraOut struct {
	Issues []jira.Hit `json:"issues"`
	Note   string     `json:"note,omitempty"`
}

type jiraIssueIn struct {
	Key string `json:"key" jsonschema:"The issue's key, e.g. PAY-123"`
}

type jiraIssueOut struct {
	Key   string `json:"key"`
	URL   string `json:"url,omitempty"`
	Issue string `json:"issue,omitempty"`
	Note  string `json:"note,omitempty"`
}

// The most of an issue get_jira_issue returns, in characters: description and comments are cut
// to fit, the newest comments kept.
const jiraIssueLimit = 12000

// addJiraTools offers the connected Jira projects' issues (step 9d) to runs and laptop tools:
// finding issues about something, and reading one with its comments and links.
func addJiraTools(srv *mcp.Server, src *Sources, record func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error) {
	if src == nil || src.Jira == nil {
		return
	}
	addTool(srv, &mcp.Tool{
		Name:        "search_jira",
		Description: "Find issues in the team's Jira projects by their words: summary, description and comments, best matches first; or by key. Use it to learn what was decided, tried or fixed before. Returns each issue's key, type, status, summary and where the words occur.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in searchJiraIn) (*mcp.CallToolResult, searchJiraOut, error) {
		var out searchJiraOut
		var err error
		if strings.TrimSpace(in.Query) == "" {
			err = core.Invalid("Say what you're looking for.")
		} else {
			out.Issues, err = src.Jira.Search(ctx, in.Query, nil, 10)
			if err == nil && len(out.Issues) == 0 {
				out.Note = "No issue matches. Try other words."
			}
		}
		if rerr := record(ctx, req, "search_jira", in, out, err); rerr != nil {
			return nil, searchJiraOut{}, rerr
		}
		return nil, out, userError(err)
	})
	addTool(srv, &mcp.Tool{
		Name:        "get_jira_issue",
		Description: "Read a Jira issue: its status, description, links and comments (long ones cut, the newest comments kept).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in jiraIssueIn) (*mcp.CallToolResult, jiraIssueOut, error) {
		out := jiraIssueOut{Key: strings.ToUpper(strings.TrimSpace(in.Key))}
		is, err := src.Jira.Issue(ctx, in.Key)
		switch {
		case errors.Is(err, core.ErrNotFound):
			out.Note, err = "Zunft has no issue with this key; find issues with search_jira.", nil
		case err == nil:
			out.URL, out.Issue = is.URL, is.Text(jiraIssueLimit)
		}
		if rerr := record(ctx, req, "get_jira_issue", in, out, err); rerr != nil {
			return nil, jiraIssueOut{}, rerr
		}
		return nil, out, userError(err)
	})
}
