package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/memory"
)

type ListRefusalsInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

type DecideRefusalInput struct {
	IDPath
	Body struct {
		Note string `json:"note,omitempty" maxLength:"1000" doc:"The reason, when rejecting; optional for an ack"`
	}
}

// registerRefusals: agent runs dispute a confirmed shared memory with refute_memory; the open
// refusal waits here for an engineer to ack (memory corrected or retired) or reject (stays).
func registerRefusals(a huma.API, s *server) {
	tags := []string{"Memory"}
	register(a, huma.Operation{
		OperationID: "list-refusals", Method: http.MethodGet, Path: "/api/memory/refusals",
		Summary: "Refusals that wait for an engineer", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ListRefusalsInput) (*Out[[]memory.Refusal], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.memory.ListOpenRefusals(ctx, in.Limit))
	})
	register(a, huma.Operation{
		OperationID: "ack-refusal", Method: http.MethodPost, Path: "/api/memory/refusals/{id}/ack",
		Summary: "Ack a refusal: replace the disputed memory with its correction, or retire it",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DecideRefusalInput) (*Out[memory.Refusal], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.DecideRefusal(ctx, u, in.ID, true, in.Body.Note))
	})
	register(a, huma.Operation{
		OperationID: "reject-refusal", Method: http.MethodPost, Path: "/api/memory/refusals/{id}/reject",
		Summary: "Reject a refusal with a reason: the memory stays", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DecideRefusalInput) (*Out[memory.Refusal], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.memory.DecideRefusal(ctx, u, in.ID, false, in.Body.Note))
	})
}
