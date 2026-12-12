package api

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/core"
)

// register adds an operation. Its handler returns domain errors as they are: they become HTTP
// problems here, in one place, so no handler can forget to and answer a person's mistake with
// "unexpected error".
func register[I, O any](a huma.API, op huma.Operation, handler func(context.Context, *I) (*O, error)) {
	huma.Register(a, op, func(ctx context.Context, in *I) (*O, error) {
		res, err := handler(ctx, in)
		return res, apiError(err)
	})
}

// apiError turns domain errors into HTTP problems; everything else is a 500.
func apiError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, core.ErrNotFound) {
		return huma.Error404NotFound("Not found.")
	}
	if fe, ok := errors.AsType[*core.ForbiddenError](err); ok {
		return huma.Error403Forbidden(fe.Msg)
	}
	if ve, ok := errors.AsType[*core.ValidationError](err); ok {
		return huma.Error422UnprocessableEntity(ve.Msg)
	}
	return err
}

// out is a handler's answer: the body, or the error as it is.
func out[T any](v T, err error) (*Out[T], error) {
	if err != nil {
		return nil, err
	}
	return &Out[T]{Body: v}, nil
}
