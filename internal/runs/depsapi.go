package runs

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// dependencyAPI serves the runner's side of dependency requests (D99): sending a request's files,
// unpacking its result, repeating earlier requests before the agent starts, and the paused
// change a continuing run starts from.
func (s *Service) dependencyAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /run/v1/dependencies", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		work, err := s.DependencyWork(r.Context(), run)
		if err != nil {
			s.log.Error("runner api: dependency work", "run", run.ID, "err", err)
			http.Error(w, "Couldn't read the run's dependency requests.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, work)
	}))
	// A request the runner repeats before the agent starts.
	mux.HandleFunc("POST /run/v1/dependencies", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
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
		writeJSON(w, d)
	}))
	mux.HandleFunc("GET /run/v1/dependencies/{id}", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		d, err := s.ownRequest(r.Context(), run, id)
		if writeDepsError(w, err, s, run) {
			return
		}
		writeJSON(w, dependencyRequestFrom(d))
	}))
	mux.HandleFunc("POST /run/v1/dependencies/{id}/files", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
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
		writeJSON(w, d)
	}))
	mux.HandleFunc("POST /run/v1/dependencies/{id}/delivered", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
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
		writeJSON(w, d)
	}))
	// The change a run starts from, as a git bundle: the paused change a continuing run goes on
	// with, or the change QA reviews before the ack (D102).
	mux.HandleFunc("GET /run/v1/previous-change", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		var cs dbq.ChangeSet
		var err error
		switch {
		case run.ChangeSetID != nil:
			cs, err = s.q.GetChangeSet(r.Context(), *run.ChangeSetID)
		case run.ContinuesRunID != nil:
			cs, err = s.q.ChangeSetForRun(r.Context(), *run.ContinuesRunID)
		default:
			http.Error(w, "This run doesn't continue another.", http.StatusNotFound)
			return
		}
		// A part in another repository (D92).
		if name := r.URL.Query().Get("repo"); name != "" && err == nil {
			part, bundle, err := s.partBundle(r.Context(), cs.ID, name)
			if errors.Is(err, pgx.ErrNoRows) {
				http.Error(w, "The change has no part in "+name+".", http.StatusNotFound)
				return
			}
			if err != nil {
				s.log.Error("runner api: previous change's part", "run", run.ID, "repo", name, "err", err)
				http.Error(w, "Couldn't read the part.", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Zunft-Head", part.HeadSHA)
			w.Header().Set("X-Zunft-Branch", part.Branch)
			_, _ = w.Write(bundle)
			return
		}
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && cs.BundleSize == 0) {
			http.Error(w, "The run it continues left no commits.", http.StatusNotFound)
			return
		}
		var bundle []byte
		if err == nil {
			bundle, err = s.Bundle(r.Context(), cs.ID)
		}
		if err != nil {
			s.log.Error("runner api: previous change", "run", run.ID, "err", err)
			http.Error(w, "Couldn't read the previous change.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Zunft-Head", cs.HeadSha)
		w.Header().Set("X-Zunft-Branch", cs.Branch)
		_, _ = w.Write(bundle)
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
func writeDepsError(w http.ResponseWriter, err error, s *Service, run Run) bool {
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
