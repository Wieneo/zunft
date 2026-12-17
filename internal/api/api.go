// Package api is Zunft's JSON API, built with Huma (OpenAPI 3.1 generated from code).
package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/alexedwards/scs/v2"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/auth"
	"zunft/internal/briefing"
	"zunft/internal/cases"
	"zunft/internal/catalog"
	"zunft/internal/chat"
	"zunft/internal/compactor"
	"zunft/internal/consult"
	"zunft/internal/core"
	"zunft/internal/dependencies"
	"zunft/internal/egress"
	"zunft/internal/engineer"
	"zunft/internal/findings"
	"zunft/internal/indexer"
	"zunft/internal/jira"
	"zunft/internal/llm"
	"zunft/internal/memory"
	"zunft/internal/outbox"
	"zunft/internal/qa"
	"zunft/internal/relations"
	"zunft/internal/runs"
	"zunft/internal/sources"
)

// Config returns the Huma configuration (spec under /api/openapi.json, docs under /api/docs).
func Config(version string) huma.Config {
	huma.DefaultArrayNullable = false
	c := huma.DefaultConfig("Zunft API", version)
	c.Info.Description = "The team's AI hub: agents, approvals, memory and context."
	c.OpenAPIPath = "/api/openapi"
	c.DocsPath = "/api/docs"
	c.SchemasPath = "/api/schemas"
	c.CreateHooks = nil // no $schema links in responses
	c.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: "zunft_session", Description: "Browser session after SSO login"},
	}
	return c
}

// sessionOnly marks an operation as needing a logged-in user: requireSession refuses it without
// one. Every operation but logout carries it; a test checks that.
var sessionOnly = []map[string][]string{{"session": {}}}

// requireSession refuses an operation that needs a session when nobody is logged in, before its
// input is read. It's the one place that enforces it: a handler that forgot to ask for the user
// is still closed. Handlers call requireUser to get the user they act for.
func requireSession(a huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if op := ctx.Operation(); op != nil && len(op.Security) > 0 {
			if _, ok := core.UserFrom(ctx.Context()); !ok {
				_ = huma.WriteErr(a, ctx, http.StatusUnauthorized, "Please log in.")
				return
			}
		}
		next(ctx)
	}
}

type server struct {
	core      *core.Core
	log       *slog.Logger
	memory    *memory.Service
	capacity  *llm.Reports
	runs      *runs.Service
	names     *egress.Store
	outbox    *outbox.Service
	catalog   *catalog.Catalog
	links     *relations.Service
	indexer   *indexer.Service
	audit     *audit.Service
	compactor *compactor.Service
	architect *architect.Service
	engineer  *engineer.Service
	qa        *qa.Service
	deps      *dependencies.Service
	planner   *compactor.Planner
	findings  *findings.Store
	consults  *consult.Service
	sources   *sources.Service
	jira      *jira.Service
	cases     *cases.Service
	chat      *chat.Store
	threads   *chat.Threads
	repoSync  func(ctx context.Context, id uuid.UUID) error
	sm        *scs.SessionManager
	version   string
	// contextWindow is the model's, as harnesses are told.
	contextWindow int
	// startFixes triggers Zunft's automatic fixes (D95) after the Danger zone's reset, so the
	// still-eligible findings get a fresh case at once.
	startFixes func(ctx context.Context) error
}

// Services are what the API serves. Any may be nil when only the spec is generated.
type Services struct {
	Core     *core.Core
	Memory   *memory.Service
	Capacity *llm.Reports
	// The runs core and each agent's service.
	agents.Set
	Names   *egress.Store
	Outbox  *outbox.Service
	Catalog *catalog.Catalog
	// Relations: how repositories hang together (D87).
	Relations *relations.Service
	// Planner starts the Compactor's checks of open findings against related repositories (D90).
	Planner  *compactor.Planner
	Findings *findings.Store
	// Consults: nil when the egress checks aren't set up (web tools off).
	Consults *consult.Service
	// Sources: git servers whose repositories Zunft reads (D77).
	Sources *sources.Service
	// Jira: Jira projects whose issues Zunft reads (step 9d).
	Jira *jira.Service
	// Cases: pieces of work from their trigger to done (D101).
	Cases *cases.Service
	// Chat: what the chat keeps (D116), here the cases the model suggested to people.
	Chat *chat.Store
	// Threads: the chat in the UI (D117). Its Ask answers a question as a stream, outside the
	// API, for a logged-in person.
	Threads *chat.Threads
	// Briefings: get_briefing, for laptops' tools and the chat's. Outside the API.
	Briefings *briefing.Builder
	// ModelEndpoint is Zunft's model endpoint for people's harnesses at /v1/ (D116), outside the
	// API: it takes personal tokens.
	ModelEndpoint http.Handler
	// RepoSync queues fetching a repository into the repo cache.
	RepoSync func(ctx context.Context, id uuid.UUID) error
	// StartFixes triggers Zunft's automatic fixes (D95): the Danger zone's reset calls it after
	// open cases are gone, so eligible findings get a fresh case at once.
	StartFixes func(ctx context.Context) error
	// Log is the server's logger.
	Log *slog.Logger
	// GitHubWebhook receives GitHub's webhooks at /webhooks/github (D36), outside the API.
	GitHubWebhook http.Handler
	Sessions      *scs.SessionManager
	Version       string
	// ContextWindow is the model's context window in tokens (ZUNFT_RUN_CONTEXT_WINDOW).
	ContextWindow int
}

type Out[T any] struct{ Body T }

func requireUser(ctx context.Context) (core.User, error) {
	u, ok := core.UserFrom(ctx)
	if !ok {
		return core.User{}, huma.Error401Unauthorized("Please log in.")
	}
	return u, nil
}

type Status struct {
	Version string            `json:"version"`
	Worker  core.WorkerStatus `json:"worker"`
	// MemoryEngine is false when Zunft can't reach Mem0: memory can't be added or searched.
	MemoryEngine bool `json:"memoryEngine"`
	// ContextWindow is the internal model's context window in tokens, for the configuration of a
	// harness that uses the model through Zunft (D116).
	ContextWindow int `json:"contextWindow"`
}

type AuditInput struct {
	Limit  int   `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Before int64 `query:"before" minimum:"0" doc:"Return entries older than this ID (the previous page's next); 0 starts at the newest"`
}

// Register adds all operations.
func Register(a huma.API, svc Services) {
	a.UseMiddleware(requireSession(a))
	s := &server{core: svc.Core, log: svc.Log, memory: svc.Memory, capacity: svc.Capacity, runs: svc.Runs, names: svc.Names, outbox: svc.Outbox, catalog: svc.Catalog, links: svc.Relations, indexer: svc.Indexer, audit: svc.Audit, compactor: svc.Compactor, architect: svc.Architect, engineer: svc.Engineer, qa: svc.QA, deps: svc.Dependencies, planner: svc.Planner, findings: svc.Findings, consults: svc.Consults, sources: svc.Sources, jira: svc.Jira, cases: svc.Cases, chat: svc.Chat, threads: svc.Threads, repoSync: svc.RepoSync, startFixes: svc.StartFixes, sm: svc.Sessions, version: svc.Version, contextWindow: svc.ContextWindow}
	registerMemory(a, s)
	registerTokens(a, s)
	registerCapacity(a, s)
	registerRuns(a, s)
	registerNames(a, s)
	registerOutbox(a, s)
	registerCatalog(a, s)
	registerFindings(a, s)
	registerConsults(a, s)
	registerDependencies(a, s)
	registerAnswers(a, s)
	registerCases(a, s)
	registerDesigns(a, s)
	registerSources(a, s)
	registerJira(a, s)
	registerAudits(a, s)
	registerSummaries(a, s)
	registerCatalogOverview(a, s)
	registerRelations(a, s)
	registerCompactor(a, s)
	registerChat(a, s)

	register(a, huma.Operation{
		OperationID: "get-me", Method: http.MethodGet, Path: "/api/me",
		Summary: "The logged-in user", Tags: []string{"Account"}, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[core.User], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return &Out[core.User]{Body: u}, nil
	})

	register(a, huma.Operation{
		// No session needed: ending one that expired meanwhile is fine too.
		OperationID: "logout", Method: http.MethodPost, Path: "/api/auth/logout",
		Summary: "End the session", Tags: []string{"Account"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if u, ok := core.UserFrom(ctx); ok {
			if err := s.core.Audit(ctx, core.UserActor(u), "user.logout", "", nil); err != nil {
				return nil, err
			}
		}
		return nil, auth.Logout(ctx, s.sm)
	})

	register(a, huma.Operation{
		OperationID: "get-status", Method: http.MethodGet, Path: "/api/status",
		Summary: "Server version, and whether the worker and the memory engine are running", Tags: []string{"System"}, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[Status], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		w, err := s.core.WorkerStatus(ctx)
		if err != nil {
			return nil, err
		}
		return &Out[Status]{Body: Status{Version: s.version, Worker: w, MemoryEngine: s.memory.EngineReachable(ctx), ContextWindow: s.contextWindow}}, nil
	})

	register(a, huma.Operation{
		OperationID: "list-audit", Method: http.MethodGet, Path: "/api/audit",
		Summary: "The audit log, newest first", Tags: []string{"Audit"}, Security: sessionOnly,
	}, func(ctx context.Context, in *AuditInput) (*Out[core.AuditPage], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		page, err := s.core.ListAudit(ctx, in.Limit, in.Before)
		if err != nil {
			return nil, err
		}
		return &Out[core.AuditPage]{Body: page}, nil
	})
}
