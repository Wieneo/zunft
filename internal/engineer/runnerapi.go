package engineer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// ChangeRoutes serves the runner's side of a change: uploading what the Engineer made, and
// fetching the change a run starts from.
func (s *Service) ChangeRoutes(mux *http.ServeMux) {
	// The Engineer's change: a multipart form with "meta" (JSON) and "bundle" (the git bundle,
	// absent when there are no commits).
	mux.HandleFunc("POST /run/v1/change-set", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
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
			runs.WriteJSON(w, cs)
		}
	}))
	// The change a run starts from, as a git bundle: the paused change a continuing run goes on
	// with, or the change QA reviews before the ack (D102).
	mux.HandleFunc("GET /run/v1/previous-change", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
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

// ticketUploads reports whether an Engineer run that has submitted still has to upload its
// commits. A paused change (D99) and a question (D100) upload theirs too, for the run that
// continues them.
func (s *Service) ticketUploads(ctx context.Context, run runs.Run) (bool, error) {
	cs, err := s.ChangeSetForRun(ctx, run.ID)
	if err != nil || cs == nil {
		return false, err
	}
	return cs.Status == "pending" || ((cs.Status == "paused" || cs.Status == "question") && cs.UploadedAt == nil), nil
}
