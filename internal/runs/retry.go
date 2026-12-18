package runs

import (
	"context"
	"time"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/enum"
)

// Retry is when Zunft starts a failed run again on its own (D86): After that long after the run
// ended, at most Times in a row. After that, a new commit or a person starts it again. A run a
// person cancelled isn't retried.
type Retry struct {
	After time.Duration
	Times int
}

// RetryActor is Zunft as the one who starts a failed run again.
var RetryActor = core.Actor{Kind: "system", ID: "retry", Name: "Zunft"}

// RetryResult is what starting an ended run's work again did: the new run, when it started at
// once, else what happens next.
type RetryResult struct {
	RunID *uuid.UUID `json:"runId,omitempty" doc:"The new run, when it started at once"`
	Note  string     `json:"note" doc:"What happens next, when no run started yet"`
}

// RetryRun starts an ended run's work again for a person, as the run's page offers, where its
// kind of work can be: the repository's summary or audit, the review of the change, or the
// ticket's Engineer run.
func (s *Service) RetryRun(ctx context.Context, by core.User, id uuid.UUID) (RetryResult, error) {
	r, err := s.Run(ctx, id)
	if err != nil {
		return RetryResult{}, err
	}
	if r.Status == enum.RunQueued || r.Status == enum.RunRunning {
		return RetryResult{}, core.Invalid("The run hasn't ended.")
	}
	w, err := s.workOf(r)
	if err != nil {
		return RetryResult{}, err
	}
	if w.Again == nil {
		return RetryResult{}, core.Invalid("This run's work can't be started again.")
	}
	return w.Again(ctx, by, r)
}
