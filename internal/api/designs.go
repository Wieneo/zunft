package api

import (
	"context"
	"net/http"

	"zunft/internal/architect"

	"github.com/danielgtaylor/huma/v2"
)

type ApproveDesignBody struct {
	IDPath
	Body struct {
		Option int `json:"option" minimum:"0" doc:"The option to build, counted from 0"`
	}
}

type ReviseDesignBody struct {
	IDPath
	Body struct {
		Feedback string `json:"feedback,omitempty" maxLength:"4000" doc:"What the Architect should change; empty only to try a failed run again"`
	}
}

// The Architect in plan mode (D103, D112): the design of a case. Asking for a change starts one
// (open-case); an engineer approves a design that waits, and its tickets start, or sends it back
// with what to change.
func registerDesigns(a huma.API, s *server) {
	tags := []string{"Designs"}
	register(a, huma.Operation{
		OperationID: "get-design", Method: http.MethodGet, Path: "/api/designs/{id}",
		Summary: "A design with its versions, newest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[architect.Design], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.architect.Design(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "approve-design", Method: http.MethodPost, Path: "/api/designs/{id}/approve",
		Summary: "Approve an option of the design", Description: "Its tasks join the case, and the Engineer starts on each.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ApproveDesignBody) (*Out[architect.Design], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.architect.ApproveDesign(ctx, u, in.ID, in.Body.Option))
	})
	register(a, huma.Operation{
		OperationID: "revise-design", Method: http.MethodPost, Path: "/api/designs/{id}/revise",
		Summary: "Ask the Architect to revise the design", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ReviseDesignBody) (*Out[architect.Design], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.architect.ReviseDesign(ctx, u, in.ID, in.Body.Feedback))
	})
}
