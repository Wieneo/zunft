package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/egress"
)

type NameBody struct {
	Body struct {
		Text string `json:"text" maxLength:"200" doc:"e.g. a codename, a customer or an internal host"`
	}
}

type NameKindBody struct {
	Body struct {
		Text     string `json:"text" maxLength:"200" doc:"The name, as the list shows it"`
		Ordinary *bool  `json:"ordinary" nullable:"true" doc:"true: ordinary words, judged in context as plain words; false: distinctive, refused in any spelling; null: Zunft decides from its word lists"`
	}
}

func registerNames(a huma.API, s *server) {
	tags := []string{"Internal names"}
	huma.Register(a, huma.Operation{
		OperationID: "list-internal-names", Method: http.MethodGet, Path: "/api/internal-names",
		Summary:     "Internal names no outbound query may contain",
		Description: "Names added by hand, and those Zunft derives: repositories, services, Jira projects, people, email domains, hosts. Names made of ordinary words are refused as code writes them; as plain words the judge decides (D79).",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]egress.Term], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		terms, err := s.names.List(ctx)
		if terms == nil {
			terms = []egress.Term{}
		}
		return out(terms, err)
	})
	huma.Register(a, huma.Operation{
		OperationID: "add-internal-name", Method: http.MethodPost, Path: "/api/internal-names",
		Summary: "Add an internal name", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *NameBody) (*Out[egress.Term], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.names.Add(ctx, u, in.Body.Text))
	})
	huma.Register(a, huma.Operation{
		OperationID: "delete-internal-name", Method: http.MethodDelete, Path: "/api/internal-names/{id}",
		Summary: "Remove an internal name added by hand", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.names.Delete(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "set-internal-name-kind", Method: http.MethodPut, Path: "/api/internal-names/kind",
		Summary:     "Choose whether an internal name counts as ordinary words or as distinctive",
		Description: "Hosts, email domains, people's names and issue keys are always distinctive.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *NameKindBody) (*Out[egress.Term], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		t, err := s.names.SetKind(ctx, u, in.Body.Text, in.Body.Ordinary)
		return out(t, apiError(err))
	})
}
