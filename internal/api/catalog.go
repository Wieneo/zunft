package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/catalog"
)

type FactBody struct {
	Body struct {
		Service string `json:"service" maxLength:"63"`
		Kind    string `json:"kind" enum:"repo,workload,image,chart,program,owner,depends_on,alert_rule"`
		Value   string `json:"value" maxLength:"300"`
	}
}

type DecideFactBody struct {
	IDPath
	Body struct {
		Confirm bool `json:"confirm"`
	}
}

type ServicePath struct {
	Name string `path:"name" maxLength:"63"`
}

type ServiceUpdate struct {
	ServicePath
	Body struct {
		Team        string `json:"team" maxLength:"100"`
		Tier        *int   `json:"tier,omitempty" minimum:"1" maximum:"3"`
		Description string `json:"description" maxLength:"2000"`
	}
}

func registerCatalog(a huma.API, s *server) {
	tags := []string{"Catalog"}
	huma.Register(a, huma.Operation{
		OperationID: "list-services", Method: http.MethodGet, Path: "/api/services",
		Summary: "The service catalog, with every fact and where it came from", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]catalog.Service], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.catalog.List(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "update-service", Method: http.MethodPatch, Path: "/api/services/{name}",
		Summary: "Set a service's team, tier and description", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ServiceUpdate) (*Out[catalog.Service], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.catalog.Update(ctx, u, in.Name, in.Body.Team, in.Body.Tier, in.Body.Description))
	})
	huma.Register(a, huma.Operation{
		OperationID: "list-unconfirmed-facts", Method: http.MethodGet, Path: "/api/service-facts/unconfirmed",
		Summary: "Guesses discovery made, waiting for an engineer", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]catalog.Fact], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.catalog.Unconfirmed(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "add-service-fact", Method: http.MethodPost, Path: "/api/service-facts",
		Summary: "Add a fact about a service by hand", Description: "Discovery never overwrites it.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *FactBody) (*Out[catalog.Fact], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.catalog.AddFact(ctx, u, in.Body.Service, in.Body.Kind, in.Body.Value))
	})
	huma.Register(a, huma.Operation{
		OperationID: "decide-service-fact", Method: http.MethodPost, Path: "/api/service-facts/{id}/decide",
		Summary: "Confirm or reject a guess", Description: "A rejected guess isn't proposed again.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DecideFactBody) (*Out[catalog.Fact], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.catalog.Decide(ctx, u, in.ID, in.Body.Confirm))
	})
	huma.Register(a, huma.Operation{
		OperationID: "delete-service-fact", Method: http.MethodDelete, Path: "/api/service-facts/{id}",
		Summary: "Remove a fact entered by hand", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.catalog.RemoveFact(ctx, u, in.ID))
	})
}
