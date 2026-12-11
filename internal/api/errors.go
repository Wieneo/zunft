package api

import (
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"zunft/internal/core"
)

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

func out[T any](v T, err error) (*Out[T], error) {
	if err != nil {
		return nil, apiError(err)
	}
	return &Out[T]{Body: v}, nil
}
