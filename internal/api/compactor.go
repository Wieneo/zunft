package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/findings"
	"zunft/internal/runs"
)

// CompactionState is a repository's newest check of its findings against related repositories.
type CompactionState struct {
	Latest *runs.Compaction `json:"latest"`
}

func registerCompactor(a huma.API, s *server) {
	tags := []string{"Findings"}
	huma.Register(a, huma.Operation{
		OperationID: "list-pending-judgements", Method: http.MethodGet, Path: "/api/finding-judgements",
		Summary:     "Findings the Compactor found handled elsewhere",
		Description: "Open findings a related repository handles, as the Compactor judged them (D90), waiting for an engineer.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]findings.PendingJudgement], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.findings.Pending(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "accept-judgement", Method: http.MethodPost, Path: "/api/finding-judgements/{id}/accept",
		Summary:     "Agree that a finding is handled elsewhere",
		Description: "Dismisses the finding with the Compactor's reason and evidence; the next audit reads it (D88).",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[findings.Finding], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.findings.AcceptJudgement(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "keep-judgement", Method: http.MethodPost, Path: "/api/finding-judgements/{id}/keep",
		Summary:     "Say that a finding holds after all",
		Description: "The Compactor checks it again only when asked to (Check findings), and doesn't propose the place the engineer rejected again (D94).",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.findings.KeepJudgement(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "check-findings", Method: http.MethodPost, Path: "/api/repos/{id}/check-findings",
		Summary:     "Check a repository's findings against related repositories now",
		Description: "Queues a Compactor run of every open finding a related repository could handle; it starts when a slot is free.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[runs.Compaction], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.compactor.CheckNow(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "get-compaction", Method: http.MethodGet, Path: "/api/repos/{id}/compaction",
		Summary: "A repository's newest check of its findings against related repositories", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[CompactionState], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		latest, err := s.runs.LatestCompaction(ctx, in.ID)
		return out(CompactionState{Latest: latest}, err)
	})
}
