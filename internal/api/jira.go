package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"zunft/internal/jira"
)

type AddJiraProjectBody struct {
	Body struct {
		URL       string     `json:"url" maxLength:"300" doc:"The Jira Data Center server, e.g. https://jira.example.com"`
		Key       string     `json:"key" maxLength:"50" doc:"The project's key, e.g. PAY"`
		Token     string     `json:"token" maxLength:"500" doc:"The service account's personal access token; stored encrypted, never shown again"`
		LearnFrom *time.Time `json:"learnFrom,omitempty" doc:"Read issues finished since then for knowledge worth keeping; omit for none"`
	}
}

type UpdateJiraProjectBody struct {
	IDPath
	Body struct {
		Token *string `json:"token,omitempty" maxLength:"500" doc:"A new token"`
		// SetLearnFrom: LearnFrom applies (null: no issues are read for knowledge).
		SetLearnFrom bool       `json:"setLearnFrom,omitempty"`
		LearnFrom    *time.Time `json:"learnFrom,omitempty" nullable:"true" doc:"With setLearnFrom; null: none"`
	}
}

type JiraSearchInput struct {
	Query   string    `query:"q" maxLength:"200" doc:"Words, or an issue's key; empty for the newest updated"`
	Project uuid.UUID `query:"project" doc:"Only this project"`
	Limit   int       `query:"limit" minimum:"1" maximum:"100" default:"25"`
}

type JiraKeyPath struct {
	Key string `path:"key" maxLength:"60" doc:"e.g. PAY-123"`
}

func registerJira(a huma.API, s *server) {
	tags := []string{"Jira"}
	on := func(ctx context.Context) error {
		if s.jira == nil {
			return huma.Error503ServiceUnavailable("Jira isn't available in this process.")
		}
		_, err := requireUser(ctx)
		return err
	}
	huma.Register(a, huma.Operation{
		OperationID: "list-jira-projects", Method: http.MethodGet, Path: "/api/jira/projects",
		Summary: "Jira projects Zunft reads issues from", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]jira.Project], error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		return out(s.jira.List(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "add-jira-project", Method: http.MethodPost, Path: "/api/jira/projects",
		Summary:     "Connect a Jira project",
		Description: "Zunft checks that the token can read the project and search its issues, then the worker polls it every 5 minutes.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *AddJiraProjectBody) (*Out[jira.Project], error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		u, _ := requireUser(ctx)
		return out(s.jira.Add(ctx, u, jira.Input{URL: in.Body.URL, Key: in.Body.Key, Token: in.Body.Token, LearnFrom: in.Body.LearnFrom}))
	})
	huma.Register(a, huma.Operation{
		OperationID: "update-jira-project", Method: http.MethodPatch, Path: "/api/jira/projects/{id}",
		Summary: "Replace a Jira project's token, or change which finished issues are read for knowledge", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *UpdateJiraProjectBody) (*Out[jira.Project], error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		u, _ := requireUser(ctx)
		return out(s.jira.Update(ctx, u, in.ID, in.Body.Token, in.Body.SetLearnFrom, in.Body.LearnFrom))
	})
	huma.Register(a, huma.Operation{
		OperationID: "remove-jira-project", Method: http.MethodDelete, Path: "/api/jira/projects/{id}",
		Summary: "Disconnect a Jira project", Description: "Zunft forgets its token and its issues; memory entries learned from them stay.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		u, _ := requireUser(ctx)
		return nil, s.jira.Remove(ctx, u, in.ID)
	})
	huma.Register(a, huma.Operation{
		OperationID: "sync-jira-project", Method: http.MethodPost, Path: "/api/jira/projects/{id}/sync",
		Summary: "Poll a Jira project now", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		return nil, s.jira.SyncNow(ctx, in.ID)
	})
	huma.Register(a, huma.Operation{
		OperationID: "search-jira-issues", Method: http.MethodGet, Path: "/api/jira/issues",
		Summary: "Find Jira issues by their words or key", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *JiraSearchInput) (*Out[[]jira.Hit], error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		var project *uuid.UUID
		if in.Project != uuid.Nil {
			project = &in.Project
		}
		return out(s.jira.Search(ctx, in.Query, project, in.Limit))
	})
	huma.Register(a, huma.Operation{
		OperationID: "get-jira-issue", Method: http.MethodGet, Path: "/api/jira/issues/{key}",
		Summary: "A Jira issue as Zunft keeps it", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *JiraKeyPath) (*Out[jira.Issue], error) {
		if err := on(ctx); err != nil {
			return nil, err
		}
		return out(s.jira.Issue(ctx, in.Key))
	})
}
