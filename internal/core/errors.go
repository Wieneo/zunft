package core

import "errors"

// ErrNotFound means the thing doesn't exist, or the caller may not see it.
var ErrNotFound = errors.New("not found")

// ForbiddenError means the caller may see the thing but not do this to it.
type ForbiddenError struct{ Msg string }

func (e *ForbiddenError) Error() string { return e.Msg }

func Forbidden(msg string) error { return &ForbiddenError{Msg: msg} }

// ValidationError means the input doesn't make sense; Msg is written for the person who sent it.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func Invalid(msg string) error { return &ValidationError{Msg: msg} }
