package engineer

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/enum"
	"zunft/internal/runs"
)

// The change heads of a run's own case (D143): a run that may read a repository the case also
// changes reads that change at its head — QA of a case's change sees the sibling changes as
// they are, and a dependent ticket builds against the change it depends on (D144). A change is
// served to the run as its bundle, because it isn't pushed to any remote before an ack.

// CaseChangeRefs is the briefing's hook (runs.WithCaseChangeRefs): the commits of the run's
// case's other changes, by repository ID. A change counts when it is checked (ready, or under
// review) and has a bundle. The run's own change never counts: the run's repository is its
// work, not a read.
func (s *Service) CaseChangeRefs(ctx context.Context, run runs.Run) (map[uuid.UUID]string, error) {
	caseID, err := s.caseIDOfRun(ctx, run)
	if err != nil || caseID == nil {
		return nil, err
	}
	wiID := run.WorkItemID
	if wiID == nil && run.ChangeSetID != nil {
		c, err := s.q.GetChangeSet(ctx, *run.ChangeSetID)
		if err != nil {
			return nil, err
		}
		wiID = &c.WorkItemID
	}
	wis, err := s.q.WorkItemsForCase(ctx, *caseID)
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]string{}
	for _, w := range wis {
		if wiID != nil && w.ID == *wiID {
			continue
		}
		latest, err := s.q.LatestChangeSetForWorkItem(ctx, w.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if (latest.Status == enum.ChangeSetReady || latest.Status == enum.ChangeSetReviewing) && latest.BundleSize > 0 && latest.HeadSha != "" {
			out[w.RepoID] = latest.HeadSha
		}
	}
	return out, nil
}

// caseIDOfRun is the case a run belongs to: through its work item, or the change set QA
// reviews. nil, nil: the run belongs to no case.
func (s *Service) caseIDOfRun(ctx context.Context, run runs.Run) (*uuid.UUID, error) {
	wiID := run.WorkItemID
	if wiID == nil && run.ChangeSetID != nil {
		c, err := s.q.GetChangeSet(ctx, *run.ChangeSetID)
		if err != nil {
			return nil, err
		}
		wiID = &c.WorkItemID
	}
	if wiID == nil {
		return nil, nil
	}
	wi, err := s.q.GetWorkItem(ctx, *wiID)
	if err != nil {
		return nil, err
	}
	if wi.CaseID == uuid.Nil {
		return nil, nil
	}
	return &wi.CaseID, nil
}
