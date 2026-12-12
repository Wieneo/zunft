package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"zunft/internal/engineer"
	"zunft/internal/outbox"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

type RepoBody struct {
	Body struct {
		Name          string `json:"name" maxLength:"200" doc:"e.g. billing-api or example-org/billing-api"`
		Remote        string `json:"remote" maxLength:"1000" doc:"https URL, or in development an absolute path to a local repository"`
		DefaultBranch string `json:"defaultBranch,omitempty" maxLength:"200"`
		Token         string `json:"token,omitempty" doc:"https token for a private repository, stored encrypted; empty for a public one"`
	}
}

type RepoUpdate struct {
	ID   uuid.UUID `path:"id" format:"uuid"`
	Body struct {
		DefaultBranch string  `json:"defaultBranch" maxLength:"200"`
		Token         *string `json:"token,omitempty" doc:"replace the https token (empty to remove it); absent to leave it"`
	}
}

type WorkItemBody struct {
	Body struct {
		RepoID      uuid.UUID  `json:"repoId" format:"uuid"`
		Title       string     `json:"title" maxLength:"200"`
		Description string     `json:"description,omitempty" maxLength:"20000"`
		Base        string     `json:"base,omitempty" maxLength:"200" doc:"Branch to start from; the repository's default branch if empty"`
		Start       bool       `json:"start,omitempty" doc:"Start the Engineer right away"`
		FindingID   *uuid.UUID `json:"findingId,omitempty" format:"uuid" doc:"The finding it's made from: a new one is acknowledged with it, so it leaves the new findings"`
		CaseID      *uuid.UUID `json:"caseId,omitempty" format:"uuid" doc:"The open case the task joins; without one, the task opens a case of its own (D101)"`
	}
}

// Bundle is a change set's git bundle, as a file download.
type Bundle struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	Body               []byte
}

type ReviewRequestBody struct {
	Body struct {
		RepoID      uuid.UUID `json:"repoId" format:"uuid"`
		Title       string    `json:"title" maxLength:"200"`
		Description string    `json:"description,omitempty" maxLength:"20000"`
		Base        string    `json:"base" maxLength:"200" doc:"Branch, tag or commit the change starts from"`
		Head        string    `json:"head" maxLength:"200" doc:"Branch, tag or commit with the change"`
	}
}

type ListInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"200" default:"50"`
}

// RunItem is a run with what it worked on, for lists and the run page. Its workItemId is the
// task it works for: the Engineer's own, and for QA on a change before the ack the change's.
type RunItem struct {
	runs.Run
	Repo               string              `json:"repo"`
	CaseID             *uuid.UUID          `json:"caseId" format:"uuid" doc:"The case the run works for: its task's, its review's, its design's or its finding check's. None for a run about a repository alone: an audit, a summary, a compaction."`
	ReviewRequestTitle string              `json:"reviewRequestTitle,omitempty"`
	WorkItemTitle      string              `json:"workItemTitle,omitempty"`
	DesignTitle        string              `json:"designTitle,omitempty" doc:"For an Architect run: what it designs"`
	FindingTitle       string              `json:"findingTitle,omitempty" doc:"For an Auditor run that checks one finding again: the finding"`
	Task               string              `json:"task,omitempty" doc:"For a run of a review in parts: which part, or the synthesis"`
	Review             *qa.Review          `json:"review" doc:"The run's result, for QA runs that submitted"`
	Reads              []runs.ReadRepo     `json:"reads,omitempty" doc:"The other repositories the run may read (D90, D91)"`
	ChangeSet          *engineer.ChangeSet `json:"changeSet" doc:"The run's result, for Engineer runs that submitted"`
}

// WorkItemOut is a ticket with the outbox item of its change set, if one was proposed.
type WorkItemOut struct {
	engineer.WorkItem
	Outbox *outbox.Item `json:"outbox"`
}

type EventsInput struct {
	ID    uuid.UUID `path:"id" format:"uuid"`
	After int64     `query:"after" minimum:"0" doc:"Only events after this one"`
	Limit int       `query:"limit" minimum:"1" maximum:"1000" default:"500"`
}

func registerRuns(a huma.API, s *server) {
	repoTags := []string{"Repositories"}
	register(a, huma.Operation{
		OperationID: "list-repos", Method: http.MethodGet, Path: "/api/repos",
		Summary: "Repositories agents can work on", Tags: repoTags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]runs.Repo], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.runs.ListRepos(ctx))
	})
	register(a, huma.Operation{
		OperationID: "add-repo", Method: http.MethodPost, Path: "/api/repos",
		Summary: "Add a repository", Tags: repoTags, Security: sessionOnly,
	}, func(ctx context.Context, in *RepoBody) (*Out[runs.Repo], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		repo, err := s.runs.AddRepo(ctx, u, runs.RepoInput{Name: in.Body.Name, Remote: in.Body.Remote, DefaultBranch: in.Body.DefaultBranch})
		if err != nil {
			return nil, err
		}
		if in.Body.Token != "" {
			token := in.Body.Token
			if err := s.sources.SetRepoToken(ctx, u, repo.ID, &token); err != nil {
				return nil, err
			}
			return out(s.runs.Repo(ctx, repo.ID))
		}
		return out(repo, nil)
	})
	register(a, huma.Operation{
		OperationID: "update-repo", Method: http.MethodPatch, Path: "/api/repos/{id}",
		Summary: "Change a repository's default branch and test command", Tags: repoTags, Security: sessionOnly,
	}, func(ctx context.Context, in *RepoUpdate) (*Out[runs.Repo], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		repo, err := s.runs.UpdateRepo(ctx, u, in.ID, runs.RepoInput{DefaultBranch: in.Body.DefaultBranch})
		if err != nil {
			return nil, err
		}
		if in.Body.Token != nil {
			if err := s.sources.SetRepoToken(ctx, u, repo.ID, in.Body.Token); err != nil {
				return nil, err
			}
			return out(s.runs.Repo(ctx, repo.ID))
		}
		return out(repo, nil)
	})
	register(a, huma.Operation{
		OperationID: "sync-repo", Method: http.MethodPost, Path: "/api/repos/{id}/sync",
		Summary: "Fetch a repository into the repo cache now", Tags: repoTags, Security: sessionOnly,
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		if s.repoSync == nil {
			return nil, huma.Error503ServiceUnavailable("The repo cache isn't available here.")
		}
		return nil, s.repoSync(ctx, in.ID)
	})
	register(a, huma.Operation{
		OperationID: "delete-repo", Method: http.MethodDelete, Path: "/api/repos/{id}",
		Summary: "Remove a repository", Description: "Only repositories without review requests, tasks or runs.",
		Tags: repoTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, s.runs.DeleteRepo(ctx, u, in.ID)
	})

	rrTags := []string{"Review requests"}
	register(a, huma.Operation{
		OperationID: "list-review-requests", Method: http.MethodGet, Path: "/api/review-requests",
		Summary: "Review requests, newest first", Tags: rrTags, Security: sessionOnly,
	}, func(ctx context.Context, in *ListInput) (*Out[[]qa.ReviewRequest], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.qa.ListReviewRequests(ctx, in.Limit))
	})
	register(a, huma.Operation{
		OperationID: "create-review-request", Method: http.MethodPost, Path: "/api/review-requests",
		Summary: "Request a review", Description: "Stores the request and starts a QA run for it.",
		Tags: rrTags, Security: sessionOnly,
	}, func(ctx context.Context, in *ReviewRequestBody) (*Out[qa.ReviewRequest], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		return out(s.qa.CreateReviewRequest(ctx, u, qa.ReviewRequestInput{
			RepoID: b.RepoID, Title: b.Title, Description: b.Description, Base: b.Base, Head: b.Head,
		}))
	})
	register(a, huma.Operation{
		OperationID: "get-review-request", Method: http.MethodGet, Path: "/api/review-requests/{id}",
		Summary: "A review request with its latest run and review", Tags: rrTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[qa.ReviewRequest], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.qa.ReviewRequest(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "review-again", Method: http.MethodPost, Path: "/api/review-requests/{id}/review",
		Summary: "Review the change again", Description: "The worker plans the review: one QA run, or parts for a large change.",
		Tags: rrTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[qa.ReviewRequest], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.qa.ReviewAgain(ctx, u, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "cancel-review-split", Method: http.MethodPost, Path: "/api/review-splits/{id}/cancel",
		Summary: "Stop a review in parts and its runs", Tags: rrTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*struct{}, error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return nil, s.qa.CancelSplit(ctx, u, in.ID)
	})

	wiTags := []string{"Tasks"}
	register(a, huma.Operation{
		OperationID: "list-work-items", Method: http.MethodGet, Path: "/api/work-items",
		Summary: "Tasks, newest first", Tags: wiTags, Security: sessionOnly,
	}, func(ctx context.Context, in *ListInput) (*Out[[]WorkItemOut], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		list, err := s.engineer.ListWorkItems(ctx, in.Limit)
		if err != nil {
			return nil, err
		}
		items := make([]WorkItemOut, 0, len(list))
		for _, w := range list {
			it, err := s.workItemOut(ctx, w)
			if err != nil {
				return nil, err
			}
			items = append(items, it)
		}
		return &Out[[]WorkItemOut]{Body: items}, nil
	})
	register(a, huma.Operation{
		OperationID: "create-work-item", Method: http.MethodPost, Path: "/api/work-items",
		Summary: "Create a task", Description: "Optionally starts the Engineer on it.",
		Tags: wiTags, Security: sessionOnly,
	}, func(ctx context.Context, in *WorkItemBody) (*Out[engineer.WorkItem], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		return out(s.engineer.CreateWorkItem(ctx, u, engineer.WorkItemInput{
			RepoID: b.RepoID, Title: b.Title, Description: b.Description, Base: b.Base, Start: b.Start, Finding: b.FindingID, Case: b.CaseID,
		}))
	})
	register(a, huma.Operation{
		OperationID: "get-work-item", Method: http.MethodGet, Path: "/api/work-items/{id}",
		Summary: "A task with its latest run and change set", Tags: wiTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[WorkItemOut], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		w, err := s.engineer.WorkItem(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return out(s.workItemOut(ctx, w))
	})
	register(a, huma.Operation{
		OperationID: "start-engineer", Method: http.MethodPost, Path: "/api/work-items/{id}/run",
		Summary: "Start an Engineer run on a task", Tags: wiTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[runs.Run], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.engineer.StartEngineer(ctx, u, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "mark-task-merged", Method: http.MethodPost, Path: "/api/work-items/{id}/merged",
		Summary:     "Say that the task's pushed change was merged",
		Description: "A change pushed as a branch waits for its merge into the default branch. Zunft recognises it after a fetch by the pushed commit, or by its changes after a squash or a rebase. This records a person's word where it can't: the same lines changed again since, or the branch was gone before Zunft fetched it.",
		Tags:        wiTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[WorkItemOut], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		w, err := s.engineer.MarkMerged(ctx, u, in.ID)
		if err != nil {
			return nil, err
		}
		return out(s.workItemOut(ctx, w))
	})

	csTags := []string{"Change sets"}
	register(a, huma.Operation{
		OperationID: "get-change-set", Method: http.MethodGet, Path: "/api/change-sets/{id}",
		Summary: "A change set with its checks and diff", Tags: csTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[engineer.ChangeSet], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.engineer.ChangeSet(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "download-change-set", Method: http.MethodGet, Path: "/api/change-sets/{id}/bundle",
		Summary: "A change set's git bundle", Description: "Fetch it into a clone: git fetch <file> <branch>:<branch>.",
		Tags: csTags, Security: sessionOnly,
		Responses: map[string]*huma.Response{"200": {Description: "The git bundle", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}},
	}, func(ctx context.Context, in *IDPath) (*Bundle, error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		b, err := s.engineer.Bundle(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &Bundle{
			ContentType:        "application/octet-stream",
			ContentDisposition: fmt.Sprintf(`attachment; filename="cs-%s.bundle"`, in.ID.String()[:8]),
			Body:               b,
		}, nil
	})

	runTags := []string{"Runs"}
	register(a, huma.Operation{
		OperationID: "list-runs", Method: http.MethodGet, Path: "/api/runs",
		Summary: "Agent runs, newest first", Tags: runTags, Security: sessionOnly,
	}, func(ctx context.Context, in *ListInput) (*Out[[]RunItem], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		list, err := s.runs.ListRuns(ctx, in.Limit)
		if err != nil {
			return nil, err
		}
		items := make([]RunItem, 0, len(list))
		for _, r := range list {
			it, err := s.runItem(ctx, r, false)
			if err != nil {
				return nil, err
			}
			items = append(items, it)
		}
		return &Out[[]RunItem]{Body: items}, nil
	})
	register(a, huma.Operation{
		OperationID: "get-run", Method: http.MethodGet, Path: "/api/runs/{id}",
		Summary: "A run with its result", Tags: runTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[RunItem], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		r, err := s.runs.Run(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return out(s.runItem(ctx, r, true))
	})
	register(a, huma.Operation{
		OperationID: "list-run-events", Method: http.MethodGet, Path: "/api/runs/{id}/events",
		Summary: "A run's transcript", Description: "Model input and output, tool calls and notes, oldest first.",
		Tags: runTags, Security: sessionOnly,
	}, func(ctx context.Context, in *EventsInput) (*Out[[]runs.Event], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.runs.Events(ctx, in.ID, in.After, in.Limit))
	})
	register(a, huma.Operation{
		OperationID: "cancel-run", Method: http.MethodPost, Path: "/api/runs/{id}/cancel",
		Summary: "Cancel a run", Tags: runTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[runs.Run], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.runs.Cancel(ctx, u, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "retry-run", Method: http.MethodPost, Path: "/api/runs/{id}/retry",
		Summary: "Start an ended run's work again",
		Description: "The repository's summary or audit, the review of the change, or the task's Engineer run: " +
			"a new run, or one queued until a slot is free.",
		Tags: runTags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[runs.RetryResult], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		// The Compactor's checks start from its package: they need the map (D90).
		if r, err := s.runs.Run(ctx, in.ID); err == nil && r.Kind() == runs.KindCompaction && r.Status != "queued" && r.Status != "running" {
			if _, err := s.planner.CheckNow(ctx, u, r.RepoID); err != nil {
				return nil, err
			}
			return out(runs.RetryResult{Note: "The check is queued; it starts when a slot is free."}, nil)
		}
		return out(s.runs.RetryRun(ctx, u, in.ID))
	})
}

// workItemOut adds the outbox item of the ticket's change set.
func (s *server) workItemOut(ctx context.Context, w engineer.WorkItem) (WorkItemOut, error) {
	it := WorkItemOut{WorkItem: w}
	if w.ChangeSet == nil || s.outbox == nil {
		return it, nil
	}
	var err error
	it.Outbox, err = s.outbox.ForChangeSet(ctx, w.ChangeSet.ID)
	return it, err
}

func (s *server) runItem(ctx context.Context, r runs.Run, withReview bool) (RunItem, error) {
	it := RunItem{Run: r}
	repo, err := s.runs.Repo(ctx, r.RepoID)
	if err != nil {
		return it, err
	}
	it.Repo = repo.Name
	if r.ReviewRequestID != nil {
		rr, err := s.qa.ReviewRequest(ctx, *r.ReviewRequestID)
		if err != nil {
			return it, err
		}
		it.ReviewRequestTitle, it.CaseID = rr.Title, &rr.CaseID
	}
	if r.DesignID != nil {
		d, err := s.architect.Design(ctx, *r.DesignID)
		if err != nil {
			return it, err
		}
		it.DesignTitle, it.CaseID = d.Title, &d.CaseID
	}
	if r.FindingCheckID != nil {
		c, err := s.audit.FindingCheck(ctx, *r.FindingCheckID)
		if err != nil {
			return it, err
		}
		it.CaseID = &c.CaseID
		if f, err := s.findings.Get(ctx, c.FindingID); err == nil {
			it.FindingTitle = f.Title
		}
	}
	if r.PartID != nil {
		if it.Task, err = s.qa.PartLabel(ctx, *r.PartID); err != nil {
			return it, err
		}
	}
	if r.Kind() == runs.KindCompaction {
		if c, err := s.compactor.CompactionOfRun(ctx, r.ID); err == nil {
			it.Task = fmt.Sprintf("%d findings against related repositories", len(c.Findings))
		}
	}
	if withReview {
		if it.Reads, err = s.runs.RunReads(ctx, r.ID); err != nil {
			return it, err
		}
	}
	if r.Kind() == runs.KindSummary {
		if sum, err := s.indexer.SummaryOfRun(ctx, r.ID); err == nil {
			it.Task = "Summary at commit " + sum.Commit[:min(8, len(sum.Commit))]
		}
	}
	ticket := r.WorkItemID
	if r.ChangeSetID != nil {
		// QA on a change set before the ack (D102): the change set's ticket.
		cs, err := s.engineer.ChangeSet(ctx, *r.ChangeSetID)
		if err != nil {
			return it, err
		}
		ticket, it.Task = &cs.WorkItemID, "The change before the ack"
	}
	if ticket != nil {
		wi, err := s.engineer.WorkItem(ctx, *ticket)
		if err != nil {
			return it, err
		}
		it.WorkItemID, it.WorkItemTitle, it.CaseID = ticket, wi.Title, &wi.CaseID
	}
	if withReview {
		if it.Review, err = s.qa.ReviewForRun(ctx, r.ID); err != nil {
			return it, err
		}
		it.ChangeSet, err = s.engineer.ChangeSetForRun(ctx, r.ID)
	}
	return it, err
}
