package mcpserver

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/briefing"
	"zunft/internal/cases"
	"zunft/internal/catalog"
	"zunft/internal/consult"
	"zunft/internal/core"
	"zunft/internal/indexer"
	"zunft/internal/jira"
	"zunft/internal/runs"
)

// Sources are what the MCP tools read beyond memory. A nil field leaves its tools out.
type Sources struct {
	Catalog *catalog.Catalog
	// Briefings: get_briefing for laptops.
	Briefings *briefing.Builder
	// Consults: draft_consult and get_consult for laptops.
	Consults *consult.Service
	// Repos and Summaries: search_repos and get_repo_summary, over the repositories' summaries.
	Repos     *runs.Service
	Summaries *indexer.Service
	// Jira: search_jira and get_jira_issue, over the connected projects' issues.
	Jira *jira.Service
	// Cases: get_case, over the case read model (D101).
	Cases *cases.Service
}

type briefingIn struct {
	Ticket  string `json:"ticket,omitempty" jsonschema:"A ticket: a Jira issue's key, e.g. PAY-123; or a Zunft ticket's ID, or its first 8 characters as in branch names zunft/<id>-…"`
	Repo    string `json:"repo,omitempty" jsonschema:"A repository, e.g. billing-api"`
	Service string `json:"service,omitempty" jsonschema:"A service from the catalog"`
}

type briefingOut struct {
	Briefing string `json:"briefing"`
}

type serviceIn struct {
	Name string `json:"name" jsonschema:"The service's name, e.g. billing-api"`
}

type serviceOut struct {
	Service *serviceView `json:"service,omitempty"`
	Note    string       `json:"note,omitempty"`
	// When the name isn't known: the services there are.
	Services []string `json:"services,omitempty"`
}

type serviceView struct {
	Name        string              `json:"name"`
	Team        string              `json:"team,omitempty"`
	Tier        *int                `json:"tier,omitempty"`
	Description string              `json:"description,omitempty"`
	Facts       map[string][]string `json:"facts"`
	Unconfirmed []string            `json:"unconfirmed,omitempty"`
}

func addCatalogTools(srv *mcp.Server, src *Sources, record func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error) {
	if src == nil || src.Catalog == nil {
		return
	}
	addTool(srv, &mcp.Tool{
		Name:        "get_service",
		Description: "Get a service from the team's service catalog: its repositories, Kubernetes workloads, images, owners and dependencies. Facts marked unconfirmed are guesses no engineer has checked yet.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in serviceIn) (*mcp.CallToolResult, serviceOut, error) {
		out, err := getService(ctx, src.Catalog, in.Name)
		if rerr := record(ctx, req, "get_service", in, out, err); rerr != nil {
			return nil, serviceOut{}, rerr
		}
		return nil, out, userError(err)
	})
}

func getService(ctx context.Context, cat *catalog.Catalog, name string) (serviceOut, error) {
	s, err := cat.Get(ctx, strings.TrimSpace(name))
	if errors.Is(err, core.ErrNotFound) {
		names, err := cat.Names(ctx)
		if err != nil {
			return serviceOut{}, err
		}
		out := serviceOut{Note: "No service with this name. These are the services in the catalog."}
		for n := range names {
			out.Services = append(out.Services, n)
		}
		slices.Sort(out.Services)
		return out, nil
	}
	if err != nil {
		return serviceOut{}, err
	}
	v := &serviceView{Name: s.Name, Team: s.Team, Tier: s.Tier, Description: s.Description, Facts: map[string][]string{}}
	for _, f := range s.Facts {
		if f.Status == "unconfirmed" {
			v.Unconfirmed = append(v.Unconfirmed, f.Kind+": "+f.Value)
			continue
		}
		v.Facts[f.Kind] = append(v.Facts[f.Kind], f.Value)
	}
	return serviceOut{Service: v}, nil
}

// addBriefingTool offers get_briefing to engineers' tools: the same start agents get.
func (s *server) addBriefingTool(srv *mcp.Server, src *Sources) {
	if src == nil || src.Briefings == nil {
		return
	}
	addTool(srv, &mcp.Tool{
		Name:        "get_briefing",
		Description: "Get a briefing before working on something: the ticket (a Jira issue or a Zunft ticket), the Jira issues it mentions, the services it touches (owners, workloads, dependencies), the repository's summary and guidelines, related memory, open findings and recent work. Name a ticket, a repository or a service.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in briefingIn) (*mcp.CallToolResult, briefingOut, error) {
		u, err := userOf(req)
		if err != nil {
			return nil, briefingOut{}, err
		}
		text, err := src.Briefings.Build(ctx, u, briefing.Request{Ticket: in.Ticket, Repo: in.Repo, Service: in.Service})
		if err != nil {
			return nil, briefingOut{}, userError(err)
		}
		return nil, briefingOut{Briefing: text}, nil
	})
}
