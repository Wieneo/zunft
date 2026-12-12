package runs

import (
	"context"
	"time"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
)

// A running run is watched by one worker, which holds a lease on it and renews it (worker HA).
// When that worker stops, it hands the run over; when it dies, the lease lapses. Either way
// another worker watches the run on to its end. Only for backends whose runs outlive their
// worker (Kubernetes).

// ClaimSupervision takes or renews the lease on watching a running run. It's false when another
// worker holds it, or the run isn't running any more.
func (s *Service) ClaimSupervision(ctx context.Context, id uuid.UUID, supervisor string, lease time.Duration) (bool, error) {
	n, err := s.q.ClaimRunSupervision(ctx, dbq.ClaimRunSupervisionParams{ID: id, Supervisor: supervisor, Lease: dbq.Interval(lease)})
	return n > 0, err
}

// ReleaseSupervision lets the lease lapse at once, for a worker that stops.
func (s *Service) ReleaseSupervision(ctx context.Context, id uuid.UUID, supervisor string) error {
	return s.q.ReleaseRunSupervision(ctx, dbq.ReleaseRunSupervisionParams{ID: id, Supervisor: supervisor})
}

// RunsToAdopt lists running runs whose watcher's lease lapsed.
func (s *Service) RunsToAdopt(ctx context.Context, max int) ([]uuid.UUID, error) {
	return s.q.RunsToAdopt(ctx, int32(max))
}

// ClaimAnalysis reports whether this worker analyses a repository's new head: the first to ask
// does, so that each head is analysed once however many workers fetch it.
func (s *Service) ClaimAnalysis(ctx context.Context, repoID uuid.UUID, head string) (bool, error) {
	n, err := s.q.ClaimRepoAnalysis(ctx, dbq.ClaimRepoAnalysisParams{ID: repoID, Head: head})
	return n > 0, err
}

// ResetAnalysis lets the next fetch analyse the head again, after an analysis that failed.
func (s *Service) ResetAnalysis(ctx context.Context, repoID uuid.UUID, head string) error {
	return s.q.ResetRepoAnalysis(ctx, dbq.ResetRepoAnalysisParams{ID: repoID, Head: head})
}
