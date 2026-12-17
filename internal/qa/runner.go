package qa

import (
	"encoding/json"
	"io"
	"net/http"

	"zunft/internal/runs"
)

// RunnerRoutes are the runner's API routes QA serves. A native OpenCodeReview pass (D134) has
// no agent to call the submit tool, so the runner submits its findings here instead.
func (s *Service) RunnerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /run/v1/submit-review", s.runs.WithRun(func(w http.ResponseWriter, r *http.Request, run runs.Run) {
		var raw RawReviewInput
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&raw); err != nil {
			http.Error(w, "Expected a review: verdict, summary, comments and missingTests.", http.StatusBadRequest)
			return
		}
		in, err := DecodeReviewInput(raw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if _, err := s.SubmitReview(r.Context(), run, in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}
