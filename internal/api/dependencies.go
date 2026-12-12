package api

import (
	"context"
	"net/http"

	"zunft/internal/dependencies"

	"github.com/danielgtaylor/huma/v2"
)

type DecideDependenciesBody struct {
	IDPath
	Body struct {
		Reason string `json:"reason,omitempty" maxLength:"2000" doc:"Why, for the agent and the audit log; usually with a rejection"`
	}
}

// Dependency requests that wait for a person (D99): an agent asked Zunft to run a command that
// installs dependencies, and either the command is new for the repository or the files differ
// from the base commit.
func registerDependencies(a huma.API, s *server) {
	tags := []string{"Dependencies"}
	register(a, huma.Operation{
		OperationID: "list-dependency-requests", Method: http.MethodGet, Path: "/api/dependency-requests",
		Summary: "Dependency requests that wait for a decision, oldest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]dependencies.DependencyRequest], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.deps.WaitingDependencyRequests(ctx))
	})
	register(a, huma.Operation{
		OperationID: "approve-dependency-request", Method: http.MethodPost, Path: "/api/dependency-requests/{id}/approve",
		Summary: "Approve a dependency request: the command runs with internet, with these files, and is approved for the repository",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DecideDependenciesBody) (*Out[dependencies.DependencyRequest], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.deps.DecideDependencies(ctx, u, in.ID, true, in.Body.Reason))
	})
	register(a, huma.Operation{
		OperationID: "reject-dependency-request", Method: http.MethodPost, Path: "/api/dependency-requests/{id}/reject",
		Summary: "Reject a dependency request; the agent goes on without it", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *DecideDependenciesBody) (*Out[dependencies.DependencyRequest], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.deps.DecideDependencies(ctx, u, in.ID, false, in.Body.Reason))
	})
}
