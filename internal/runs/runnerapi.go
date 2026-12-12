package runs

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// RunnerAPI serves the runner inside a run, on the internal port: its briefing, whether it
// has submitted its result, and notes for its transcript. It authenticates with the run token.
// routes add what other packages serve to runners (the Engineer's change, dependencies).
func (s *Service) RunnerAPI(routes ...func(*http.ServeMux)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /run/v1/briefing", s.WithRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		b, err := s.Briefing(r.Context(), run)
		if err != nil {
			s.log.Error("runner api: briefing", "run", run.ID, "err", err)
			http.Error(w, "Couldn't build the briefing.", http.StatusInternalServerError)
			return
		}
		WriteJSON(w, b)
	}))
	mux.HandleFunc("GET /run/v1/state", s.WithRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		upload := false
		if work, err := s.workOf(run); err == nil && work.Uploads != nil && run.SubmittedAt != nil {
			if upload, err = work.Uploads(r.Context(), run); err != nil {
				http.Error(w, "Couldn't read the run's state.", http.StatusInternalServerError)
				return
			}
		}
		WriteJSON(w, map[string]any{"status": run.Status, "submitted": run.SubmittedAt != nil, "upload": upload})
	}))
	// The addresses in the repository, from the runner after cloning: once, before the agent
	// starts.
	mux.HandleFunc("POST /run/v1/urls", s.WithRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		var in struct {
			URLs []string `json:"urls"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&in); err != nil {
			http.Error(w, "Expected {\"urls\": [\"https://…\"]}.", http.StatusBadRequest)
			return
		}
		err := s.ReportRepoURLs(r.Context(), run, in.URLs)
		switch {
		case errors.Is(err, ErrTooLate):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			s.log.Error("runner api: urls", "run", run.ID, "err", err)
			http.Error(w, "Couldn't store the addresses.", http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.HandleFunc("POST /run/v1/notes", s.WithRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Text) == "" {
			http.Error(w, "Expected {\"text\": \"…\"}.", http.StatusBadRequest)
			return
		}
		s.Note(r.Context(), run.ID, strings.TrimSpace(in.Text))
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, add := range routes {
		add(mux)
	}
	return mux
}

// WithRun lets a handler serve the run whose token the request carries.
func (s *Service) WithRun(h func(http.ResponseWriter, *http.Request, Run)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		run, err := s.ActiveRunForToken(r.Context(), token)
		if err != nil {
			http.Error(w, "A token of an active run is required.", http.StatusUnauthorized)
			return
		}
		h(w, r, run)
	}
}

// WriteJSON answers a runner with v as JSON.
func WriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
