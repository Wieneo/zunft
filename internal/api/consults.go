package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/consult"
)

type ConsultsInput struct {
	Status string `query:"status" enum:"blocked,waiting,approved,answered,rejected,withdrawn," doc:"Only consults with this status"`
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"200"`
}

type EditConsultBody struct {
	IDPath
	Body struct {
		Question string `json:"question" maxLength:"4000"`
	}
}

type AnswerConsultBody struct {
	IDPath
	Body struct {
		Answer string `json:"answer" maxLength:"50000"`
		Model  string `json:"model,omitempty" maxLength:"100" doc:"The model that answered, after an approval; empty for your own answer"`
	}
}

type RejectConsultBody struct {
	IDPath
	Body struct {
		Reason string `json:"reason" maxLength:"1000"`
	}
}

func registerConsults(a huma.API, s *server) {
	tags := []string{"Consults"}
	huma.Register(a, huma.Operation{
		OperationID: "list-consults", Method: http.MethodGet, Path: "/api/consults",
		Summary: "Consults, newest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ConsultsInput) (*Out[[]consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.List(ctx, u, in.Status, in.Limit))
	})
	huma.Register(a, huma.Operation{
		OperationID: "consult-stats", Method: http.MethodGet, Path: "/api/consults/stats",
		Summary: "What left the company: approved consults per day, and the daily limit", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[consult.Stats], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.consults.Stats(ctx))
	})
	huma.Register(a, huma.Operation{
		OperationID: "get-consult", Method: http.MethodGet, Path: "/api/consults/{id}",
		Summary: "A consult", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.Get(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "edit-consult", Method: http.MethodPatch, Path: "/api/consults/{id}",
		Summary: "Edit an open consult's question; the checks run again", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *EditConsultBody) (*Out[consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.Edit(ctx, u, in.ID, in.Body.Question))
	})
	huma.Register(a, huma.Operation{
		OperationID: "approve-consult", Method: http.MethodPost, Path: "/api/consults/{id}/approve",
		Summary:     "Approve a consult, to send it to an external model yourself",
		Description: "The checks run once more, and the team has a daily limit.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.Approve(ctx, u, in.ID))
	})
	huma.Register(a, huma.Operation{
		OperationID: "answer-consult", Method: http.MethodPost, Path: "/api/consults/{id}/answer",
		Summary: "Record an answer: a model's, pasted back after the approval, or your own",
		Tags:    tags, Security: sessionOnly,
	}, func(ctx context.Context, in *AnswerConsultBody) (*Out[consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.Answer(ctx, u, in.ID, in.Body.Answer, in.Body.Model))
	})
	huma.Register(a, huma.Operation{
		OperationID: "reject-consult", Method: http.MethodPost, Path: "/api/consults/{id}/reject",
		Summary: "Reject an open consult, with a reason", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *RejectConsultBody) (*Out[consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.Reject(ctx, u, in.ID, in.Body.Reason))
	})
	huma.Register(a, huma.Operation{
		OperationID: "withdraw-consult", Method: http.MethodPost, Path: "/api/consults/{id}/withdraw",
		Summary: "Withdraw your own open consult", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[consult.Consult], error) {
		if err := s.consultsOn(); err != nil {
			return nil, err
		}
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.consults.Withdraw(ctx, u, in.ID))
	})
}

// consultsOn: without the egress checks (the model proxy runs only in the server), there are
// no consults.
func (s *server) consultsOn() error {
	if s.consults == nil {
		return huma.Error503ServiceUnavailable("Consults aren't available in this process.")
	}
	return nil
}
