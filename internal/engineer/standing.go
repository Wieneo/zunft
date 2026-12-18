package engineer

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/pipeline"
	"zunft/internal/runs"
)

// Where a task stands is the pipeline package's to say, from what is recorded of it. Here is the
// one place that hands it the Engineer's records: the board and the code that starts reviews and
// pushes both go through taskOf, so they look at the same facts.

// Task is what the task's records say about where it stands. What the outbox knows of its push
// and the decisions that wait for people are added by those that know them.
func (wi WorkItem) Task() pipeline.Task {
	t := taskOf(wi.ID, wi.LatestRun, wi.ChangeSet, wi.PullRequests)
	t.DefaultBranch = wi.Repo.DefaultBranch
	// Who sent the task back, for a run on a person's input: words only, as the checks and QA's
	// run are.
	if wi.LatestRun != nil {
		for _, in := range wi.Inputs {
			if in.RunID == wi.LatestRun.ID {
				t.InputBy = in.By
			}
		}
	}
	return t
}

// taskOf puts a task's latest run, its latest change set and its pull requests as the pipeline
// reads them. The change set counts when the latest run handed it in; an earlier run's only says
// which round of QA's requests the run answers.
func taskOf(id uuid.UUID, run *runs.Run, latest *ChangeSet, pulls []runs.PullRequest) pipeline.Task {
	t := pipeline.Task{ID: id, Run: run, Pulls: pulls, Rounds: maxQARounds}
	switch {
	case run == nil || latest == nil:
	case latest.RunID == run.ID:
		t.Change = &pipeline.Change{Status: latest.Status, Merged: latest.MergedAt != nil}
		if latest.QA != nil {
			t.Change.QA = latest.QA.RunStatus
		}
	case run.Reason == enum.RunRevision:
		t.Round = latest.QARounds + 1
	}
	return t
}

// CaseTasks is what the records say of every task of a case, read through q: in the transaction
// that holds the case's lock and decides what its tasks do together. It reads what the tasks'
// stages follow from; what only words a status (QA's run, a pull request's checks) is left out.
func (s *Service) CaseTasks(ctx context.Context, q *dbq.Queries, caseID uuid.UUID) ([]pipeline.Task, error) {
	wis, err := q.WorkItemsForCase(ctx, caseID)
	if err != nil {
		return nil, err
	}
	out := make([]pipeline.Task, 0, len(wis))
	for _, wi := range wis {
		var run *runs.Run
		if r, err := q.LatestRunForWorkItem(ctx, &wi.ID); err == nil {
			rr := runs.RunFrom(r)
			run = &rr
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		var latest *ChangeSet
		if c, err := q.LatestChangeSetForWorkItem(ctx, wi.ID); err == nil {
			cs := changeSetFrom(c)
			latest = &cs
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		prs, err := q.PullRequestsForWorkItem(ctx, &wi.ID)
		if err != nil {
			return nil, err
		}
		pulls := make([]runs.PullRequest, len(prs))
		for i, p := range prs {
			pulls[i] = runs.PullRequestFrom(p)
		}
		out = append(out, taskOf(wi.ID, run, latest, pulls))
	}
	return out, nil
}
