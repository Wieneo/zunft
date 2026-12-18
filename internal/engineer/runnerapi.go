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
	"zunft/internal/enum"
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
	// A sibling change of the run's own case, as a git bundle (D143): a run that reads a
	// repository the case also changes is checked out at that change's head, which no remote has
	// yet — the change isn't pushed before an ack. The run must be allowed to read the repository
	// (its briefing names it), and the change must be one of its own case's, checked.
	mux.HandleFunc("GET /run/v1/change-set-bundle", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		repo, err := s.runs.RepoByName(r.Context(), r.URL.Query().Get("repo"))
		if err != nil {
			http.Error(w, "No such repository.", http.StatusNotFound)
			return
		}
		ok, err := s.runs.MayFetch(r.Context(), run, repo.ID)
		if err != nil || !ok {
			http.Error(w, "This run can't read that repository.", http.StatusForbidden)
			return
		}
		caseID, err := s.caseIDOfRun(r.Context(), run)
		if err != nil || caseID == nil {
			if err != nil {
				s.log.Error("runner api: case change", "run", run.ID, "err", err)
			}
			http.Error(w, "This run belongs to no case.", http.StatusNotFound)
			return
		}
		row, err := s.q.CaseChangeSetByRepoHead(r.Context(), dbq.CaseChangeSetByRepoHeadParams{
			CaseID: *caseID, RepoID: repo.ID, HeadSha: r.URL.Query().Get("head"),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "No checked change of this repository at that head in this case.", http.StatusNotFound)
			return
		}
		if err != nil {
			s.log.Error("runner api: case change", "run", run.ID, "err", err)
			http.Error(w, "Couldn't read the case's change.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Zunft-Head", row.HeadSha)
		w.Header().Set("X-Zunft-Branch", row.Branch)
		_, _ = w.Write(row.Bundle)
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
	return cs.Status == enum.ChangeSetPending || ((cs.Status == enum.ChangeSetPaused || cs.Status == enum.ChangeSetQuestion) && cs.UploadedAt == nil), nil
}
