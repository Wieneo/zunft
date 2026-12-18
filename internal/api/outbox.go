package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/outbox"
	"zunft/internal/qa"
)

type OutboxListInput struct {
	Status string `query:"status" enum:"pending,acked,running,done,failed,rejected,superseded,withdrawn," doc:"Only items with this status"`
	Limit  int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

// RejectBody rejects an outbox item; the push of a task's change can go back to the Engineer
// with the reason (D136).
type RejectBody struct {
	IDPath
	Body struct {
		Reason   string `json:"reason" maxLength:"1000" doc:"Why, in a sentence: it feeds back into tuning the agents"`
		SendBack bool   `json:"sendBack,omitempty" doc:"For the push of a task's change: send the change back to the Engineer, who goes on from its commits and does what the reason asks. Without it the change ends here"`
	}
}

// ReviewEditBody is an engineer's version of QA's review, before it's posted (D31).
type ReviewEditBody struct {
	IDPath
	Body struct {
		Verdict      string       `json:"verdict" enum:"approve,comment,request_changes" doc:"Shown in words: the review on GitHub only comments"`
		Summary      string       `json:"summary" minLength:"1" maxLength:"4000"`
		Comments     []qa.Comment `json:"comments" maxItems:"15"`
		MissingTests []string     `json:"missingTests" maxItems:"20"`
	}
}

func registerOutbox(a huma.API, s *server) {
	tags := []string{"Outbox"}
	register(a, huma.Operation{
		OperationID: "list-outbox", Method: http.MethodGet, Path: "/api/outbox",
		Summary: "Writes outside Zunft, newest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *OutboxListInput) (*Out[[]outbox.Item], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.outbox.List(ctx, in.Status, in.Limit))
	})
	register(a, huma.Operation{
		OperationID: "get-outbox-item", Method: http.MethodGet, Path: "/api/outbox/{id}",
		Summary: "One outbox item", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[outbox.Item], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		it, err := s.outbox.Get(ctx, in.ID)
		return out(it, err)
	})
	register(a, huma.Operation{
		OperationID: "ack-outbox-item", Method: http.MethodPost, Path: "/api/outbox/{id}/ack",
		Summary: "Ack an item", Description: "Zunft then carries it out as the bot. A failed item can be acked again.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[outbox.Item], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.outbox.Ack(ctx, u, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "get-outbox-review", Method: http.MethodGet, Path: "/api/outbox/{id}/review",
		Summary: "The review an item posts on a pull request", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[qa.Review], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		rv, err := s.outbox.Review(ctx, in.ID)
		return out(rv, err)
	})
	register(a, huma.Operation{
		OperationID: "edit-outbox-review", Method: http.MethodPut, Path: "/api/outbox/{id}/review",
		Summary: "Change QA's review before it's posted", Description: "Only while the item waits for an ack (D31).",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ReviewEditBody) (*Out[qa.Review], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		rv, err := s.outbox.EditReview(ctx, u, in.ID, qa.ReviewInput{
			Verdict: in.Body.Verdict, Summary: in.Body.Summary, Comments: in.Body.Comments, MissingTests: in.Body.MissingTests,
		})
		return out(rv, err)
	})
	register(a, huma.Operation{
		OperationID: "reject-outbox-item", Method: http.MethodPost, Path: "/api/outbox/{id}/reject",
		Summary: "Reject an item, with a reason", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *RejectBody) (*Out[outbox.Item], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.outbox.Reject(ctx, u, in.ID, in.Body.Reason, in.Body.SendBack))
	})
}
