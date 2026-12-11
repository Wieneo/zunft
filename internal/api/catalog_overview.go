package api

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/findings"
	"zunft/internal/runs"
)

// CatalogRepo is a repository as the catalog lists it: where it comes from, what its summary
// says, the services it runs as, and what needs attention.
type CatalogRepo struct {
	runs.Repo
	Source    string   `json:"source" doc:"The git server it comes from, e.g. GitLab · platform/payments; empty when added by hand"`
	Kind      string   `json:"kind" doc:"From its newest summary; empty without one"`
	Languages []string `json:"languages"`
	Purpose   string   `json:"purpose"`
	// SummaryState is the newest summary's: none, queued, running, failed or done. SummaryCurrent: the
	// newest finished summary describes the branch as last fetched.
	SummaryState    string           `json:"summaryState" enum:"none,queued,running,failed,done"`
	SummaryCurrent  bool             `json:"summaryCurrent"`
	Findings        int              `json:"findings" doc:"Open findings"`
	SeriousFindings int              `json:"seriousFindings" doc:"Open findings of medium or high severity"`
	RunsAs          []CatalogService `json:"runsAs" doc:"The services built or deployed from it"`
	NeedsAttention  bool             `json:"needsAttention" doc:"High-severity findings, a failed summary or a failed fetch"`
}

// CatalogService is a service of a repository, and where it runs.
type CatalogService struct {
	Name      string   `json:"name"`
	Confirmed bool     `json:"confirmed" doc:"False: the catalog's guess, not confirmed yet"`
	Workloads []string `json:"workloads" doc:"namespace/Kind/name"`
}

func registerCatalogOverview(a huma.API, s *server) {
	huma.Register(a, huma.Operation{
		OperationID: "catalog-repos", Method: http.MethodGet, Path: "/api/catalog/repos",
		Summary: "The catalog's repositories with their summaries, services and findings",
		Tags:    []string{"Catalog"}, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]CatalogRepo], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.catalogRepos(ctx))
	})
}

func (s *server) catalogRepos(ctx context.Context) ([]CatalogRepo, error) {
	repos, err := s.runs.ListRepos(ctx)
	if err != nil {
		return nil, err
	}
	sums, err := s.runs.SummaryOverview(ctx)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{}
	if s.sources != nil {
		srcs, err := s.sources.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, src := range srcs {
			kind := "GitHub"
			if src.Kind == "gitlab" {
				kind = "GitLab"
			}
			labels[src.ID.String()] = kind + " · " + src.Scope
		}
	}
	open := map[string]findings.OpenCount{}
	if s.findings != nil {
		counts, err := s.findings.OpenPerRepo(ctx)
		if err != nil {
			return nil, err
		}
		for id, c := range counts {
			open[id.String()] = c
		}
	}
	// The services each repository runs as: those with a repo fact naming it.
	byRepo := map[string][]CatalogService{}
	if s.catalog != nil {
		svcs, err := s.catalog.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, svc := range svcs {
			var workloads []string
			for _, f := range svc.Facts {
				if f.Kind == "workload" && f.Status == "active" {
					workloads = append(workloads, f.Value)
				}
			}
			if workloads == nil {
				workloads = []string{}
			}
			for _, f := range svc.Facts {
				if f.Kind == "repo" && f.Status != "rejected" {
					byRepo[f.Value] = append(byRepo[f.Value], CatalogService{Name: svc.Name, Confirmed: f.Status == "active", Workloads: workloads})
				}
			}
		}
	}
	out := []CatalogRepo{}
	for _, r := range repos {
		if r.ArchivedAt != nil {
			continue
		}
		c := CatalogRepo{Repo: r, Languages: []string{}, SummaryState: "none", RunsAs: byRepo[r.Name]}
		if r.SourceID != nil {
			c.Source = labels[r.SourceID.String()]
		}
		if b, ok := sums[r.ID]; ok {
			c.SummaryState, c.SummaryCurrent = b.State, b.Current
			if b.Fields != nil {
				c.Kind, c.Purpose = b.Fields.Kind, b.Fields.Purpose
				c.Languages = append(c.Languages, b.Fields.Languages...)
			}
		}
		if c.RunsAs == nil {
			c.RunsAs = []CatalogService{}
		}
		// Services with workloads first: those are where the code runs.
		slices.SortStableFunc(c.RunsAs, func(a, b CatalogService) int { return len(b.Workloads) - len(a.Workloads) })
		o := open[r.ID.String()]
		c.Findings, c.SeriousFindings = o.Total, o.Serious
		c.NeedsAttention = o.High > 0 || c.SummaryState == "failed" || r.SyncError != ""
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b CatalogRepo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
