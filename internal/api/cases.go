package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/cases"
)

type CloseCaseBody struct {
	IDPath
	Body struct {
		Reason string `json:"reason,omitempty" maxLength:"1000" doc:"Why nobody works on it any more"`
	}
}

// Cases (D101): a piece of work from its trigger to done, across agents and repositories. Work
// shows them: what waits for people, the pipeline by stage, and what ended lately.
func registerCases(a huma.API, s *server) {
	tags := []string{"Cases"}
	huma.Register(a, huma.Operation{
		OperationID: "list-cases", Method: http.MethodGet, Path: "/api/cases",
		Summary: "Open cases and those that ended in the last week, newest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]cases.Case], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.cases.List(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "get-case", Method: http.MethodGet, Path: "/api/cases/{id}",
		Summary: "A case with its tickets, reviews, decisions and timeline", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[cases.CaseDetail], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.cases.Detail(ctx, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "recheck-case", Method: http.MethodPost, Path: "/api/cases/{id}/recheck",
		Summary: "Ask the Auditor to check the case's finding again", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[cases.Case], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.cases.Recheck(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "close-case", Method: http.MethodPost, Path: "/api/cases/{id}/close",
		Summary: "Close a case nobody should work on any more", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *CloseCaseBody) (*Out[cases.Case], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.cases.Close(ctx, u, in.ID, in.Body.Reason))
	})
}
