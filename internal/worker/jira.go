package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"zunft/internal/jira"
)

// JiraSyncArgs polls a Jira project for issues updated since (jira), or every project when
// ProjectID is empty.
type JiraSyncArgs struct {
	ProjectID uuid.UUID `json:"projectId,omitzero"`
}

func (JiraSyncArgs) Kind() string { return "jira_sync" }

func (JiraSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 3, UniqueOpts: river.UniqueOpts{
		ByArgs:  true,
		ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled},
	}}
}

func (q RunQueue) EnqueueJiraSync(ctx context.Context, id uuid.UUID) error {
	_, err := q.Client.Insert(ctx, JiraSyncArgs{ProjectID: id}, nil)
	return err
}

type jiraSyncWorker struct {
	river.WorkerDefaults[JiraSyncArgs]
	jira *jira.Service
	log  *slog.Logger
}

func (w *jiraSyncWorker) Timeout(*river.Job[JiraSyncArgs]) time.Duration { return 30 * time.Minute }

func (w *jiraSyncWorker) Work(ctx context.Context, job *river.Job[JiraSyncArgs]) error {
	ids := []uuid.UUID{job.Args.ProjectID}
	if job.Args.ProjectID == uuid.Nil {
		var err error
		if ids, err = w.jira.ProjectIDs(ctx); err != nil {
			return err
		}
	}
	for _, id := range ids {
		res, err := w.jira.Sync(ctx, id)
		if err != nil {
			// Recorded on the project for the UI; the next poll tries again.
			w.log.Warn("jira: poll failed", "project", id, "err", err)
			continue
		}
		if res.Updated > 0 || res.Deleted > 0 {
			w.log.Info("jira: polled", "project", id, "updated", res.Updated, "deleted", res.Deleted, "full", res.Full)
		}
	}
	return nil
}

// JiraLearnArgs reads finished Jira issues for knowledge worth keeping (jira.Learner).
type JiraLearnArgs struct{}

func (JiraLearnArgs) Kind() string { return "jira_learn" }

// One pass at a time: a pass makes one model call per issue, at the lowest priority.
func (JiraLearnArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateScheduled,
	}}}
}

type jiraLearnWorker struct {
	river.WorkerDefaults[JiraLearnArgs]
	learner *jira.Learner
	log     *slog.Logger
}

// learnBatch is how many issues one pass reads; the next pass follows 5 minutes later.
const learnBatch = 20

func (w *jiraLearnWorker) Timeout(*river.Job[JiraLearnArgs]) time.Duration { return time.Hour }

func (w *jiraLearnWorker) Work(ctx context.Context, _ *river.Job[JiraLearnArgs]) error {
	res, err := w.learner.Learn(ctx, learnBatch)
	if res.Read > 0 || res.Failed > 0 {
		w.log.Info("jira: read finished issues", "read", res.Read, "failed", res.Failed, "proposed", res.Proposed)
	}
	return err
}
