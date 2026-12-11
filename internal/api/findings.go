package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/findings"
)

type FindingsInput struct {
	Status string `query:"status" enum:"new,acknowledged,resolved,dismissed," doc:"Only findings with this status"`
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"200"`
}

type DecideFindingBody struct {
	IDPath
	Body struct {
		Status string `json:"status" enum:"new,acknowledged,resolved,dismissed"`
		Reason string `json:"reason,omitempty" maxLength:"1000" doc:"Required to dismiss: it feeds back into the detector"`
	}
}

func registerFindings(a huma.API, s *server) {
	tags := []string{"Findings"}
	huma.Register(a, huma.Operation{
		OperationID: "list-findings", Method: http.MethodGet, Path: "/api/findings",
		Summary: "What the sweeps flagged, most severe first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *FindingsInput) (*Out[[]findings.Finding], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.findings.List(ctx, in.Status, in.Limit))
	})
	huma.Register(a, huma.Operation{
		OperationID: "get-finding", Method: http.MethodGet, Path: "/api/findings/{id}",
		Summary: "One finding", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[findings.Finding], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.findings.Get(ctx, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "finding-stats", Method: http.MethodGet, Path: "/api/findings/stats",
		Summary: "How each detector's findings fared", Description: "A detector whose findings mostly get dismissed needs fixing or removing.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]findings.DetectorStats], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.findings.Stats(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "decide-finding", Method: http.MethodPost, Path: "/api/findings/{id}/status",
		Summary: "Acknowledge, resolve, dismiss (with a reason) or reopen a finding", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DecideFindingBody) (*Out[findings.Finding], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.findings.Decide(ctx, u, in.ID, in.Body.Status, in.Body.Reason))
	})
}
