package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"zunft/internal/relations"
)

type HideLinkInput struct {
	Body struct {
		From uuid.UUID `json:"from"`
		To   uuid.UUID `json:"to"`
		Kind string    `json:"kind" enum:"calls,library,deploys"`
	}
}

type NotOursInput struct {
	Body struct {
		From uuid.UUID `json:"from"`
		Uses string    `json:"uses" minLength:"1" maxLength:"500"`
	}
}

func registerRelations(a huma.API, s *server) {
	tags := []string{"Catalog"}
	huma.Register(a, huma.Operation{
		OperationID: "get-relations", Method: http.MethodGet, Path: "/api/relations",
		Summary:     "How the repositories hang together",
		Description: "Every link between active repositories, from every git server: which calls which, which uses which as a library, which deploys which (D87). Hidden links are left out.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[relations.RepoGraph], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.links.Graph(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "get-repo-relations", Method: http.MethodGet, Path: "/api/repos/{id}/relations",
		Summary:     "A repository's links",
		Description: "Its links, hidden ones included, and what its summary says it uses that no link answers yet.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[relations.RepoLinks], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.links.ForRepo(ctx, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "add-repo-link", Method: http.MethodPost, Path: "/api/repo-links",
		Summary: "Add a link between two repositories", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *struct{ Body relations.LinkInput }) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.links.Add(ctx, u, in.Body))
	})
	huma.Register(a, huma.Operation{
		OperationID: "hide-repo-link", Method: http.MethodPost, Path: "/api/repo-links/hide",
		Summary: "Hide a link the catalog shows", Description: "Removing the hiding shows it again.", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *HideLinkInput) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.links.Hide(ctx, u, in.Body.From, in.Body.To, in.Body.Kind))
	})
	huma.Register(a, huma.Operation{
		OperationID: "repo-uses-not-ours", Method: http.MethodPost, Path: "/api/repo-links/not-ours",
		Summary: "Mark what a summary names as not one of our repositories", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *NotOursInput) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.links.NotOurs(ctx, u, in.Body.From, in.Body.Uses))
	})
	huma.Register(a, huma.Operation{
		OperationID: "remove-repo-link", Method: http.MethodDelete, Path: "/api/repo-links/{id}",
		Summary: "Undo an engineer's link, hiding or not-ours", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.links.Remove(ctx, u, in.ID))
	})
}
