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

type RemoveDependencyCommandBody struct {
	IDPath
	Body struct {
		Command string `json:"command" minLength:"1" maxLength:"1000" doc:"The approved command, exactly as it was asked for"`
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
	register(a, huma.Operation{
		OperationID: "repo-dependencies", Method: http.MethodGet, Path: "/api/repos/{id}/dependencies",
		Summary: "What holds for a repository's dependency requests without asking: approved commands, and remembered rejections",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[dependencies.RepoDecisions], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.deps.RepoDecisions(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "remove-dependency-command", Method: http.MethodPost, Path: "/api/repos/{id}/dependencies/remove-command",
		Summary: "Take back a command's approval for a repository: asked for again, it waits for an engineer",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *RemoveDependencyCommandBody) (*Out[dependencies.RepoDecisions], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if err := s.deps.RemoveCommand(ctx, u, in.ID, in.Body.Command); err != nil {
			return nil, err
		}
		return out(s.deps.RepoDecisions(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "forget-dependency-rejection", Method: http.MethodPost, Path: "/api/dependency-requests/{id}/forget",
		Summary: "Take back a remembered rejection: the same command with the same files waits for an engineer again",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[dependencies.RepoDecisions], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		repo, err := s.deps.ForgetRejection(ctx, u, in.ID)
		if err != nil {
			return nil, err
		}
		return out(s.deps.RepoDecisions(ctx, repo))
	})
}
