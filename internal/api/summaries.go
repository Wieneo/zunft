package api

import (
	"context"
	"net/http"

	"zunft/internal/indexer"

	"github.com/danielgtaylor/huma/v2"
)

type RepoSearchInput struct {
	Query string `query:"q" minLength:"1" maxLength:"200" doc:"What the repository does, e.g. invoices"`
}

func registerSummaries(a huma.API, s *server) {
	tags := []string{"Repositories"}
	register(a, huma.Operation{
		OperationID: "repo-summary", Method: http.MethodGet, Path: "/api/repos/{id}/summary",
		Summary: "A repository's summary: the newest finished one, and one being written or failed since",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[indexer.SummaryState], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.indexer.SummaryState(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "summarize-repo", Method: http.MethodPost, Path: "/api/repos/{id}/summarize",
		Summary: "Summarise a repository now", Description: "Queues a summary first in line: an Indexer run starts at once if fewer than ZUNFT_SUMMARY_PARALLEL run, else when one ends, and reads the default branch as the worker last fetched it.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[indexer.RepoSummary], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.indexer.SummarizeNow(ctx, u, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "search-repos", Method: http.MethodGet, Path: "/api/repos/search",
		Summary: "Find repositories by what their summaries say", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *RepoSearchInput) (*Out[[]indexer.SearchHit], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.indexer.SearchRepos(ctx, in.Query, 20))
	})
}
