package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/chat"
)

func registerChat(a huma.API, s *server) {
	tags := []string{"Chat"}

	register(a, huma.Operation{
		OperationID: "get-case-suggestion", Method: http.MethodGet, Path: "/api/case-suggestions/{id}",
		Summary:     "A case the model suggested to you",
		Description: "What the case would say (D116): the model suggested it while you talked with it, in the chat or through your harness. Nothing has started. Opening the case is the usual operation, with these values or your own.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[chat.SuggestedCase], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if s.chat == nil {
			return nil, huma.Error404NotFound("Not found.")
		}
		return out(s.chat.Suggestion(ctx, u, in.ID))
	})
}
