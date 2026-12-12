package api

import (
	"context"
	"net/http"

	"zunft/internal/architect"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
)

type DesignBody struct {
	Body struct {
		RepoID      uuid.UUID  `json:"repoId" format:"uuid" doc:"The repository the change starts from; the Architect reads its related ones too"`
		Title       string     `json:"title" maxLength:"200"`
		Description string     `json:"description,omitempty" maxLength:"20000"`
		FindingID   *uuid.UUID `json:"findingId,omitempty" format:"uuid" doc:"The finding it's for: a new one is acknowledged with it"`
		CaseID      *uuid.UUID `json:"caseId,omitempty" format:"uuid" doc:"The open case the design joins; without one, it opens a case of its own"`
	}
}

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

// The Architect in plan mode (D103): a design for a case, which an engineer approves, and its
// tickets start, or sends back with what to change.
func registerDesigns(a huma.API, s *server) {
	tags := []string{"Designs"}
	register(a, huma.Operation{
		OperationID: "create-design", Method: http.MethodPost, Path: "/api/designs",
		Summary: "Ask the Architect for a design", Description: "Opens a case, or joins one, and starts the Architect.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DesignBody) (*Out[architect.Design], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		return out(s.architect.CreateDesign(ctx, u, architect.DesignCreate{RepoID: b.RepoID, Title: b.Title, Description: b.Description, Finding: b.FindingID, Case: b.CaseID}))
	})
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
		Summary: "Approve an option of the design", Description: "Its tickets join the case, and the Engineer starts on each.",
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
