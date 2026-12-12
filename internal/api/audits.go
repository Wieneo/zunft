package api

import (
	"context"
	"net/http"

	"zunft/internal/audit"

	"github.com/danielgtaylor/huma/v2"
)

func registerAudits(a huma.API, s *server) {
	tags := []string{"Repositories"}
	register(a, huma.Operation{
		OperationID: "repo-audit", Method: http.MethodGet, Path: "/api/repos/{id}/audit",
		Summary: "A repository's audits: the newest finished one, and one queued, running or failed since",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[audit.AuditState], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.audit.AuditState(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "audit-repo", Method: http.MethodPost, Path: "/api/repos/{id}/audit",
		Summary:     "Audit a repository now",
		Description: "Queues an audit first in line (D81): an Auditor run starts at once if fewer than ZUNFT_AUDIT_PARALLEL run, else when one ends, and reads the default branch as the worker last fetched it.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[audit.RepoAudit], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.audit.AuditNow(ctx, u, in.ID))
	})
}
