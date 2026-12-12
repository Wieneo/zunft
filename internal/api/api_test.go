package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"zunft/internal/core"
)

// public are the operations that need no session.
var public = map[string]bool{"logout": true}

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// Every operation but the public ones declares that it needs a session, and is refused without
// one before anything of it runs: the services behind this API are all nil here, so a handler
// that ran would crash the test.
func TestOperationsNeedASession(t *testing.T) {
	r := chi.NewRouter()
	a := humachi.New(r, Config("test"))
	Register(a, Services{})
	n := 0
	for path, item := range a.OpenAPI().Paths {
		for method, op := range map[string]*huma.Operation{
			http.MethodGet: item.Get, http.MethodPost: item.Post, http.MethodPut: item.Put,
			http.MethodPatch: item.Patch, http.MethodDelete: item.Delete,
		} {
			if op == nil {
				continue
			}
			n++
			if public[op.OperationID] {
				if len(op.Security) != 0 {
					t.Errorf("%s is public but declares a session", op.OperationID)
				}
				continue
			}
			if len(op.Security) == 0 {
				t.Errorf("%s (%s %s) doesn't declare that it needs a session", op.OperationID, method, path)
				continue
			}
			url := pathParam.ReplaceAllString(path, "00000000-0000-0000-0000-000000000000")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, httptest.NewRequest(method, url, strings.NewReader("{}")))
			if res.Code != http.StatusUnauthorized {
				t.Errorf("%s (%s %s) without a session: %d, want 401", op.OperationID, method, path, res.Code)
			}
		}
	}
	if n < 100 {
		t.Errorf("only %d operations found: the walk over the API is broken", n)
	}
}

// Domain errors become the HTTP problems the UI shows; anything else stays an internal error.
func TestErrorMapping(t *testing.T) {
	status := func(err error) int {
		if se, ok := errors.AsType[huma.StatusError](apiError(err)); ok {
			return se.GetStatus()
		}
		return http.StatusInternalServerError
	}
	for _, tc := range []struct {
		err  error
		want int
	}{
		{core.ErrNotFound, http.StatusNotFound},
		{core.Invalid("Title must be 1 to 200 characters."), http.StatusUnprocessableEntity},
		{core.Forbidden("You cannot confirm a memory you proposed."), http.StatusForbidden},
		{errors.New("connection refused"), http.StatusInternalServerError},
	} {
		if got := status(tc.err); got != tc.want {
			t.Errorf("%v: status %d, want %d", tc.err, got, tc.want)
		}
	}
	if apiError(nil) != nil {
		t.Error("no error must stay no error")
	}
	if got := apiError(core.Invalid("Too long.")); !strings.Contains(got.Error(), "Too long.") {
		t.Errorf("the message for the person is lost: %v", got)
	}
}
