package dependencies

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/runs"
)

// DependencyRoutes serves the runner's side of dependency requests (D99): sending a request's
// files, unpacking its result, and repeating earlier requests before the agent starts.
func (s *Service) DependencyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /run/v1/dependencies", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		work, err := s.DependencyWork(r.Context(), run)
		if err != nil {
			s.log.Error("runner api: dependency work", "run", run.ID, "err", err)
			http.Error(w, "Couldn't read the run's dependency requests.", http.StatusInternalServerError)
			return
		}
		runs.WriteJSON(w, work)
	}))
	// A request the runner repeats before the agent starts.
	mux.HandleFunc("POST /run/v1/dependencies", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		var in struct {
			Command string   `json:"command"`
			Paths   []string `json:"paths"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			http.Error(w, "Expected {\"command\": \"…\", \"paths\": [\"…\"]}.", http.StatusBadRequest)
			return
		}
		d, err := s.RequestDependencies(r.Context(), run, DependencyInput{Command: in.Command, Paths: in.Paths}, true)
		if writeDepsError(w, err, s, run) {
			return
		}
		runs.WriteJSON(w, d)
	}))
	mux.HandleFunc("GET /run/v1/dependencies/{id}", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		d, err := s.ownRequest(r.Context(), run, id)
		if writeDepsError(w, err, s, run) {
			return
		}
		runs.WriteJSON(w, dependencyRequestFrom(d))
	}))
	mux.HandleFunc("POST /run/v1/dependencies/{id}/files", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var in struct {
			Files   []DependencyFile `json:"files"`
			Missing []string         `json:"missing"`
			// Problem: why the runner can't send them.
			Problem string `json:"problem"`
		}
		// Content goes as JSON strings, which escaping can make larger than the files.
		if err := json.NewDecoder(io.LimitReader(r.Body, 3*MaxDependencyBytes)).Decode(&in); err != nil {
			http.Error(w, "Expected {\"files\": [{\"path\": …, \"content\": …}], \"missing\": […]}, within the size limit.", http.StatusBadRequest)
			return
		}
		var d DependencyRequest
		var err error
		if p := strings.TrimSpace(in.Problem); p != "" {
			if _, err = s.ownRequest(r.Context(), run, id); err == nil {
				d, err = s.FailDependencies(r.Context(), id, p)
			}
		} else {
			d, err = s.UploadDependencyFiles(r.Context(), run, id, in.Files, in.Missing)
		}
		if writeDepsError(w, err, s, run) {
			return
		}
		runs.WriteJSON(w, d)
	}))
	mux.HandleFunc("POST /run/v1/dependencies/{id}/delivered", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var in struct {
			Problem string `json:"problem"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			http.Error(w, "Expected {\"problem\": \"\"}.", http.StatusBadRequest)
			return
		}
		d, err := s.DeliveredDependencies(r.Context(), run, id, in.Problem)
		if writeDepsError(w, err, s, run) {
			return
		}
		runs.WriteJSON(w, d)
	}))
}

func pathID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Not a request's ID.", http.StatusNotFound)
	}
	return id, err == nil
}

// writeDepsError answers with err, if there is one.
func writeDepsError(w http.ResponseWriter, err error, s *Service, run runs.Run) bool {
	if err == nil {
		return false
	}
	var ve *core.ValidationError
	switch {
	case errors.Is(err, core.ErrNotFound):
		http.Error(w, "No such request of this run.", http.StatusNotFound)
	case errors.As(err, &ve):
		http.Error(w, ve.Error(), http.StatusBadRequest)
	default:
		s.log.Error("runner api: dependencies", "run", run.ID, "err", err)
		http.Error(w, "Couldn't handle the dependency request.", http.StatusInternalServerError)
	}
	return true
}
