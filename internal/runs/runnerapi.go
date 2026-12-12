package runs

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"zunft/internal/core"
)

// RunnerAPI serves the runner inside a run, on the internal port: its briefing, whether it
// has submitted its result, and notes for its transcript. It authenticates with the run token.
func (s *Service) RunnerAPI() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /run/v1/briefing", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		b, err := s.Briefing(r.Context(), run)
		if err != nil {
			s.log.Error("runner api: briefing", "run", run.ID, "err", err)
			http.Error(w, "Couldn't build the briefing.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, b)
	}))
	mux.HandleFunc("GET /run/v1/state", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		upload := false
		if run.Role == RoleEngineer && run.SubmittedAt != nil {
			cs, err := s.ChangeSetForRun(r.Context(), run.ID)
			if err != nil {
				http.Error(w, "Couldn't read the run's state.", http.StatusInternalServerError)
				return
			}
			// A paused change (D99) and a question (D100) upload their commits too, for the run
			// that continues them.
			upload = cs != nil && (cs.Status == "pending" || ((cs.Status == "paused" || cs.Status == "question") && cs.UploadedAt == nil))
		}
		writeJSON(w, map[string]any{"status": run.Status, "submitted": run.SubmittedAt != nil, "upload": upload})
	}))
	// The Engineer's change: a multipart form with "meta" (JSON) and "bundle" (the git bundle,
	// absent when there are no commits).
	mux.HandleFunc("POST /run/v1/change-set", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
		r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxChangeSetBytes+(1<<20))
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "Expected a multipart form within the size limit: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		var up Upload
		if err := json.Unmarshal([]byte(r.FormValue("meta")), &up); err != nil {
			http.Error(w, "The meta part must be JSON.", http.StatusBadRequest)
			return
		}
		if f, _, err := r.FormFile("bundle"); err == nil {
			up.Bundle, err = io.ReadAll(f)
			f.Close()
			if err != nil {
				http.Error(w, "Couldn't read the bundle.", http.StatusBadRequest)
				return
			}
		}
		// The other repositories' bundles (D92), as bundle:<repository>.
		for i, o := range up.Repos {
			f, _, err := r.FormFile("bundle:" + o.Repo)
			if err != nil {
				http.Error(w, "No bundle for "+o.Repo+".", http.StatusBadRequest)
				return
			}
			up.Repos[i].Bundle, err = io.ReadAll(f)
			f.Close()
			if err != nil {
				http.Error(w, "Couldn't read the bundle for "+o.Repo+".", http.StatusBadRequest)
				return
			}
		}
		cs, err := s.UploadChangeSet(r.Context(), run, up)
		switch {
		case errors.Is(err, ErrNothingToUpload):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			var ve *core.ValidationError
			if errors.As(err, &ve) {
				http.Error(w, ve.Error(), http.StatusBadRequest)
				return
			}
			s.log.Error("runner api: change set", "run", run.ID, "err", err)
			http.Error(w, "Couldn't store the change set.", http.StatusInternalServerError)
		default:
			writeJSON(w, cs)
		}
	}))
	// The addresses in the repository, from the runner after cloning: once, before the agent
	// starts.
	mux.HandleFunc("POST /run/v1/urls", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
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
	s.dependencyAPI(mux)
	mux.HandleFunc("POST /run/v1/notes", s.withRun(func(w http.ResponseWriter, r *http.Request, run Run) {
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
	return mux
}

func (s *Service) withRun(h func(http.ResponseWriter, *http.Request, Run)) http.HandlerFunc {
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

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
