package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/runs"
)

func registerAudits(a huma.API, s *server) {
	tags := []string{"Repositories"}
	huma.Register(a, huma.Operation{
		OperationID: "repo-audit", Method: http.MethodGet, Path: "/api/repos/{id}/audit",
		Summary: "A repository's audits: the newest finished one, and one queued, running or failed since",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[runs.AuditState], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.runs.AuditState(ctx, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "audit-repo", Method: http.MethodPost, Path: "/api/repos/{id}/audit",
		Summary:     "Audit a repository now",
		Description: "Queues an audit first in line (D81): an Auditor run starts at once if fewer than ZUNFT_AUDIT_PARALLEL run, else when one ends, and reads the default branch as the worker last fetched it.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[runs.RepoAudit], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.runs.AuditNow(ctx, u, in.ID))
	})
}
