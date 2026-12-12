package mcpserver

import (
	"context"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/core"
	"zunft/internal/indexer"
	"zunft/internal/runs"
)

type searchReposIn struct {
	Query string `json:"query" jsonschema:"What you're looking for, e.g. invoices, payment retries or ledger API"`
}

type searchReposOut struct {
	Repos []indexer.SearchHit `json:"repos"`
	Note  string              `json:"note,omitempty"`
}

type repoSummaryIn struct {
	Repo string `json:"repo" jsonschema:"The repository's name, e.g. example-org/billing-api"`
}

type repoSummaryOut struct {
	Repo    string `json:"repo"`
	Commit  string `json:"commit,omitempty"`
	Summary string `json:"summary,omitempty"`
	Note    string `json:"note,omitempty"`
}

// addRepoTools offers the repositories' summaries (D77) to runs and laptop tools: finding the
// repository that does something, and reading what a repository is before working in it.
func addRepoTools(srv *mcp.Server, src *Sources, record func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error) {
	if src == nil || src.Repos == nil || src.Summaries == nil {
		return
	}
	addTool(srv, &mcp.Tool{
		Name:        "search_repos",
		Description: "Find the team's repositories by what they do: searches the summaries Zunft keeps of every repository, and the names of those not summarised yet. Returns each match's name, kind and purpose; a repository without a summary has neither.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in searchReposIn) (*mcp.CallToolResult, searchReposOut, error) {
		hits, err := src.Summaries.SearchRepos(ctx, in.Query, 8)
		out := searchReposOut{Repos: hits}
		if err == nil && len(hits) == 0 {
			out.Note = "No repository matches. Try other words."
		}
		if rerr := record(ctx, req, "search_repos", in, out, err); rerr != nil {
			return nil, searchReposOut{}, rerr
		}
		return nil, out, userError(err)
	})
	addTool(srv, &mcp.Tool{
		Name:        "get_repo_summary",
		Description: "Read Zunft's summary of a repository: what it's for, how to build and test it, its structure, what it offers and uses, where it's deployed, its conventions. Use it instead of cloning a repository you only need to understand.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in repoSummaryIn) (*mcp.CallToolResult, repoSummaryOut, error) {
		out, err := repoSummary(ctx, src.Repos, src.Summaries, in.Repo)
		if rerr := record(ctx, req, "get_repo_summary", in, out, err); rerr != nil {
			return nil, repoSummaryOut{}, rerr
		}
		return nil, out, userError(err)
	})
}

func repoSummary(ctx context.Context, svc *runs.Service, sums *indexer.Service, name string) (repoSummaryOut, error) {
	name = strings.TrimSpace(name)
	repo, err := svc.RepoByName(ctx, name)
	if errors.Is(err, core.ErrNotFound) {
		return repoSummaryOut{Repo: name, Note: "No repository with this name; find it with search_repos."}, nil
	}
	if err != nil {
		return repoSummaryOut{}, err
	}
	sum, err := sums.LatestSummary(ctx, repo.ID)
	if err != nil {
		return repoSummaryOut{}, err
	}
	if sum == nil {
		return repoSummaryOut{Repo: repo.Name, Note: "Zunft hasn't summarised this repository yet."}, nil
	}
	out := repoSummaryOut{Repo: repo.Name, Commit: sum.Commit, Summary: sum.Text}
	if repo.HeadSHA != "" && repo.HeadSHA != sum.Commit {
		out.Note = "The default branch has moved on since this summary was written; details may have changed."
	}
	return out, nil
}
