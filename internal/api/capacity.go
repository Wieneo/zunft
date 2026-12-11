package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/llm"
)

func registerCapacity(a huma.API, s *server) {
	huma.Register(a, huma.Operation{
		OperationID: "get-capacity", Method: http.MethodGet, Path: "/api/capacity",
		Summary:     "How much of the model Zunft uses",
		Description: "The model proxy's limit on calls at once, its settings, and the calls of the last 24 hours.",
		Tags:        []string{"Capacity"}, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[llm.Capacity], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		c, err := s.capacity.Capacity(ctx, time.Now())
		if err != nil {
			return nil, err
		}
		return &Out[llm.Capacity]{Body: c}, nil
	})
}
