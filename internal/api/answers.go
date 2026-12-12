package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/engineer"
	"zunft/internal/runs"
)

type AnswerBody struct {
	IDPath
	Body struct {
		Answer string `json:"answer" minLength:"1" maxLength:"4000" doc:"What the Engineer should do; the run that continues the task reads it"`
	}
}

// The Engineer's questions (D100): an Engineer run that can't go on without a decision ends with
// a question; answering it starts a run that continues the task from that run's commits.
func registerAnswers(a huma.API, s *server) {
	tags := []string{"Change sets"}
	register(a, huma.Operation{
		OperationID: "list-engineer-questions", Method: http.MethodGet, Path: "/api/engineer-questions",
		Summary: "The Engineer's questions nobody answered yet, oldest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]engineer.EngineerQuestion], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.engineer.OpenQuestions(ctx))
	})
	register(a, huma.Operation{
		OperationID: "answer-change-set", Method: http.MethodPost, Path: "/api/change-sets/{id}/answer",
		Summary: "Answer the question a change set asks, and continue the task in a new run", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *AnswerBody) (*Out[runs.Run], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.engineer.AnswerQuestion(ctx, u, in.ID, in.Body.Answer))
	})
}
