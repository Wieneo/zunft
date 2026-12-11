package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/memory"
)

type MemoryListInput struct {
	View  string `query:"view" enum:"review,team,repo,global,personal" default:"review"`
	Query string `query:"q" doc:"Search text; empty lists the newest entries"`
	Limit int    `query:"limit" minimum:"1" maximum:"100" default:"50"`
}

type ProposeBody struct {
	Content  string `json:"content" minLength:"1" maxLength:"4000"`
	Scope    string `json:"scope" enum:"personal,repo,team,global" default:"personal"`
	ScopeRef string `json:"scopeRef,omitempty" doc:"The repo or service, for scope repo"`
}

type IDPath struct {
	ID uuid.UUID `path:"id" format:"uuid"`
}

type RejectInput struct {
	ID   uuid.UUID `path:"id" format:"uuid"`
	Body struct {
		Note string `json:"note,omitempty" maxLength:"500" doc:"Why, for whoever proposed it"`
	}
}

type EditInput struct {
	ID   uuid.UUID `path:"id" format:"uuid"`
	Body struct {
		Content  string `json:"content,omitempty" maxLength:"4000" doc:"New text; empty keeps it"`
		Scope    string `json:"scope,omitempty" enum:"repo,team,global" doc:"New shared scope; empty keeps it"`
		ScopeRef string `json:"scopeRef,omitempty"`
	}
}

type ShareInput struct {
	ID   uuid.UUID `path:"id" format:"uuid"`
	Body struct {
		Scope    string `json:"scope" enum:"repo,team,global"`
		ScopeRef string `json:"scopeRef,omitempty"`
	}
}

type ApprovalsSummary struct {
	Total   int `json:"total"`
	Memory  int `json:"memory"`
	Outbox  int `json:"outbox"`
	Catalog int `json:"catalog"`
	// Consults that wait for an engineer: open, or approved and not answered yet.
	Consults int `json:"consults"`
	// Dependency requests that wait for a decision (D99).
	Dependencies int `json:"dependencies"`
	// The Engineer's questions that wait for an answer (D100).
	Questions int `json:"questions"`
	// The Architect's designs that wait for an engineer (D103).
	Designs int `json:"designs"`
}

func registerMemory(a huma.API, s *server) {
	tags := []string{"Memory"}

	huma.Register(a, huma.Operation{
		OperationID: "list-memory", Method: http.MethodGet, Path: "/api/memory",
		Summary: "List or search memory", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *MemoryListInput) (*Out[[]memory.Entry], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if in.Query != "" {
			return out(s.memory.Search(ctx, u, in.Query, memory.View(in.View), in.Limit))
		}
		return out(s.memory.List(ctx, u, memory.View(in.View), in.Limit))
	})

	huma.Register(a, huma.Operation{
		OperationID: "propose-memory", Method: http.MethodPost, Path: "/api/memory",
		Summary: "Add an entry", Description: "Personal memories are available immediately; shared memories require confirmation.",
		Tags: tags, Security: sessionOnly, DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct{ Body ProposeBody }) (*Out[[]memory.Entry], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.Propose(ctx, core.UserActor(u), &u, memory.ProposeInput{
			Text: in.Body.Content, Scope: memory.Scope(in.Body.Scope), ScopeRef: in.Body.ScopeRef, Source: "Zunft UI",
			Verbatim: true,
		}))
	})

	huma.Register(a, huma.Operation{
		OperationID: "confirm-memory", Method: http.MethodPost, Path: "/api/memory/{id}/confirm",
		Summary: "Confirm a shared entry", Description: "Makes it available to agents, or renews the confirmation of a confirmed one.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[memory.Entry], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.Confirm(ctx, u, in.ID))
	})

	huma.Register(a, huma.Operation{
		OperationID: "reject-memory", Method: http.MethodPost, Path: "/api/memory/{id}/reject",
		Summary: "Reject a proposed shared entry", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *RejectInput) (*Out[memory.Entry], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.Reject(ctx, u, in.ID, in.Body.Note))
	})

	huma.Register(a, huma.Operation{
		OperationID: "edit-memory", Method: http.MethodPatch, Path: "/api/memory/{id}",
		Summary: "Edit an entry", Description: "An edited confirmed shared memory requires confirmation again.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *EditInput) (*Out[memory.Entry], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.Edit(ctx, u, in.ID, memory.EditInput{
			Content: in.Body.Content, Scope: memory.Scope(in.Body.Scope), ScopeRef: in.Body.ScopeRef,
		}))
	})

	huma.Register(a, huma.Operation{
		OperationID: "share-memory", Method: http.MethodPost, Path: "/api/memory/{id}/share",
		Summary: "Propose a personal entry for a shared scope", Tags: tags, Security: sessionOnly,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *ShareInput) (*Out[memory.Entry], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.Share(ctx, u, in.ID, memory.Scope(in.Body.Scope), in.Body.ScopeRef))
	})

	huma.Register(a, huma.Operation{
		OperationID: "delete-memory", Method: http.MethodDelete, Path: "/api/memory/{id}",
		Summary: "Delete a personal entry", Tags: tags, Security: sessionOnly, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.memory.Delete(ctx, u, in.ID))
	})

	huma.Register(a, huma.Operation{
		OperationID: "approvals-summary", Method: http.MethodGet, Path: "/api/approvals/summary",
		Summary: "How many items wait for an ack", Tags: []string{"Approvals"}, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[ApprovalsSummary], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		n, err := s.memory.CountProposed(ctx)
		if err != nil {
			return nil, err
		}
		o := 0
		if s.outbox != nil {
			if o, err = s.outbox.CountPending(ctx); err != nil {
				return nil, err
			}
		}
		k := 0
		if s.catalog != nil {
			if k, err = s.catalog.CountUnconfirmed(ctx); err != nil {
				return nil, err
			}
		}
		cs := 0
		if s.consults != nil {
			if cs, err = s.consults.ToHandle(ctx); err != nil {
				return nil, err
			}
		}
		deps, qs := 0, 0
		if s.runs != nil {
			if deps, err = s.runs.CountWaitingDependencyRequests(ctx); err != nil {
				return nil, err
			}
			if qs, err = s.runs.CountOpenQuestions(ctx); err != nil {
				return nil, err
			}
		}
		var ds int
		if s.runs != nil {
			if ds, err = s.runs.CountProposedDesigns(ctx); err != nil {
				return nil, err
			}
		}
		return out(ApprovalsSummary{Total: n + o + k + cs + deps + qs + ds, Memory: n, Outbox: o, Catalog: k, Consults: cs, Dependencies: deps, Questions: qs, Designs: ds}, nil)
	})
}
