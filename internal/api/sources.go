package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/sources"
)

type AddSourceBody struct {
	Body struct {
		Kind     string   `json:"kind" enum:"github,gitlab"`
		URL      string   `json:"url,omitempty" maxLength:"300" doc:"The server; empty for github.com"`
		Scope    string   `json:"scope" maxLength:"300" doc:"The GitHub organisation (or user), or the GitLab group's path"`
		Token    string   `json:"token,omitempty" maxLength:"500" doc:"Read-only; stored encrypted, never shown again. Empty: public repositories only"`
		Includes []string `json:"includes,omitempty" maxItems:"50" doc:"Only repositories whose path matches one of these patterns, e.g. payments/*"`
		Excludes []string `json:"excludes,omitempty" maxItems:"50" doc:"No repositories whose path matches one of these patterns"`
	}
}

type UpdateSourceBody struct {
	IDPath
	Body struct {
		Token    *string  `json:"token,omitempty" maxLength:"500" doc:"A new token; empty removes it"`
		Includes []string `json:"includes,omitempty" maxItems:"50"`
		Excludes []string `json:"excludes,omitempty" maxItems:"50"`
	}
}

func registerSources(a huma.API, s *server) {
	tags := []string{"Sources"}
	on := func() error {
		if s.sources == nil {
			return huma.Error503ServiceUnavailable("Sources aren't available in this process.")
		}
		return nil
	}
	register(a, huma.Operation{
		OperationID: "list-sources", Method: http.MethodGet, Path: "/api/sources",
		Summary: "Git servers Zunft reads repositories from", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]sources.Source], error) {
		if err := on(); err != nil {
			return nil, err
		}
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.sources.List(ctx))
	})
	register(a, huma.Operation{
		OperationID: "add-source", Method: http.MethodPost, Path: "/api/sources",
		Summary:     "Add a GitHub organisation or a GitLab group",
		Description: "Zunft checks that it can list the repositories, then the worker adds them and keeps them in step.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *AddSourceBody) (*Out[sources.Source], error) {
		if err := on(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.sources.Add(ctx, u, sources.Input{
			Kind: in.Body.Kind, URL: in.Body.URL, Scope: in.Body.Scope, Token: in.Body.Token,
			Includes: in.Body.Includes, Excludes: in.Body.Excludes,
		}))
	})
	register(a, huma.Operation{
		OperationID: "update-source", Method: http.MethodPatch, Path: "/api/sources/{id}",
		Summary: "Replace a source's token or change its filters", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *UpdateSourceBody) (*Out[sources.Source], error) {
		if err := on(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.sources.Update(ctx, u, in.ID, in.Body.Token, in.Body.Includes, in.Body.Excludes))
	})
	register(a, huma.Operation{
		OperationID: "remove-source", Method: http.MethodDelete, Path: "/api/sources/{id}",
		Summary: "Remove a source", Description: "Its repositories stay, archived, for their history.", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		if err := on(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, s.sources.Remove(ctx, u, in.ID)
	})
	register(a, huma.Operation{
		OperationID: "sync-source", Method: http.MethodPost, Path: "/api/sources/{id}/sync",
		Summary: "List a source's repositories now", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		if err := on(); err != nil {
			return nil, err
		}
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return nil, s.sources.SyncNow(ctx, in.ID)
	})
	register(a, huma.Operation{
		OperationID: "get-github-app", Method: http.MethodGet, Path: "/api/sources/app",
		Summary:     "The GitHub App and where it's installed",
		Description: "The App's installations, as the worker last listed them: where it's installed, on which repositories it could list, and when (D128).",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[sources.AppStatus], error) {
		if err := on(); err != nil {
			return nil, err
		}
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.sources.AppStatus(ctx), nil)
	})
	register(a, huma.Operation{
		OperationID: "sync-github-app", Method: http.MethodPost, Path: "/api/sources/app/sync",
		Summary: "List the App's installations now", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := on(); err != nil {
			return nil, err
		}
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return nil, s.sources.SyncAppNow(ctx)
	})
}
