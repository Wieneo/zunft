package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/core"
)

type TokenCreateBody struct {
	Name      string `json:"name" minLength:"1" maxLength:"80" doc:"E.g. “Crush on my laptop”"`
	ValidDays int    `json:"validDays" minimum:"1" maximum:"365" default:"90"`
}

type CreatedToken struct {
	Token  core.Token `json:"token"`
	Secret string     `json:"secret" doc:"The token. It is returned only once."`
}

func registerTokens(a huma.API, s *server) {
	tags := []string{"Personal tokens"}

	huma.Register(a, huma.Operation{
		OperationID: "list-tokens", Method: http.MethodGet, Path: "/api/tokens",
		Summary: "Your personal tokens", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]core.Token], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.core.ListTokens(ctx, u))
	})

	huma.Register(a, huma.Operation{
		OperationID: "create-token", Method: http.MethodPost, Path: "/api/tokens",
		Summary: "Create a personal token", Description: "Authenticates OpenCode or Crush against Zunft's MCP server on behalf of the user.",
		Tags: tags, Security: sessionOnly, DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct{ Body TokenCreateBody }) (*Out[CreatedToken], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		tok, secret, err := s.core.CreateToken(ctx, u, in.Body.Name, time.Duration(in.Body.ValidDays)*24*time.Hour)
		return out(CreatedToken{Token: tok, Secret: secret}, err)
	})

	huma.Register(a, huma.Operation{
		OperationID: "revoke-token", Method: http.MethodDelete, Path: "/api/tokens/{id}",
		Summary: "Revoke a personal token", Tags: tags, Security: sessionOnly, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, apiError(s.core.RevokeToken(ctx, u, in.ID))
	})
}
