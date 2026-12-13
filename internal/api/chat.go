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

	// The chat's threads (D117). A question is asked, and its answer streamed, at POST
	// /api/chat/ask, which is outside this API: it answers with server-sent events.
	register(a, huma.Operation{
		OperationID: "list-chat-threads", Method: http.MethodGet, Path: "/api/chat/threads",
		Summary: "Your chats, the one you asked in last first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]chat.ThreadSummary], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if s.threads == nil {
			return &Out[[]chat.ThreadSummary]{Body: []chat.ThreadSummary{}}, nil
		}
		return out(s.threads.List(ctx, u))
	})

	register(a, huma.Operation{
		OperationID: "get-chat-thread", Method: http.MethodGet, Path: "/api/chat/threads/{id}",
		Summary:     "One of your chats, with its questions and answers",
		Description: "Each answer says what it rests on: what Zunft looked up for it, what it looked up earlier in the chat, or the model alone. It also lists the files and Jira issues it names that Zunft never showed the model.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[chat.Thread], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if s.threads == nil {
			return nil, huma.Error404NotFound("Not found.")
		}
		return out(s.threads.Get(ctx, u, in.ID))
	})

	register(a, huma.Operation{
		OperationID: "delete-chat-thread", Method: http.MethodDelete, Path: "/api/chat/threads/{id}",
		Summary: "Delete one of your chats", Tags: tags, Security: sessionOnly, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if s.threads == nil {
			return nil, huma.Error404NotFound("Not found.")
		}
		return nil, s.threads.Delete(ctx, u, in.ID)
	})
}
