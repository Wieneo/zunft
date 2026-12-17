package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"zunft/internal/cases"
)

type CloseCaseBody struct {
	IDPath
	Body struct {
		Reason string `json:"reason,omitempty" maxLength:"1000" doc:"Why nobody works on it any more"`
	}
}

type ResetCasesBody struct {
	Body struct {
		Confirm string `json:"confirm" doc:"The exact words to reset them, as the page shows"`
	}
}

// ResetCasesResult says how many open cases were deleted.
type ResetCasesResult struct {
	Deleted int `json:"deleted" doc:"How many open cases were deleted"`
}

type OpenCaseBody struct {
	Body struct {
		RepoID      uuid.UUID  `json:"repoId" format:"uuid" doc:"The repository the change starts from; the Architect reads its related ones too"`
		Title       string     `json:"title" maxLength:"200"`
		Description string     `json:"description,omitempty" maxLength:"20000"`
		FindingID   *uuid.UUID `json:"findingId,omitempty" format:"uuid" doc:"The finding it's for: a new one is acknowledged with it, so it leaves the new findings"`
		CaseID      *uuid.UUID `json:"caseId,omitempty" format:"uuid" doc:"The open case the change joins; without one, it opens a case of its own (D101)"`
	}
}

// Cases (D101): a piece of work from its trigger to done, across agents and repositories. Work
// shows them: what waits for people, the pipeline by stage, and what ended lately.
func registerCases(a huma.API, s *server) {
	tags := []string{"Cases"}
	register(a, huma.Operation{
		OperationID: "open-case", Method: http.MethodPost, Path: "/api/cases",
		Summary:     "Ask for a change",
		Description: "Opens a case for the change, or adds it to an open one. The Architect plans it first: which repositories it touches and a task for each; the Engineer then works on the tasks (D112). Where the Architect doesn't run, the Engineer starts on the task as it was asked.",
		Tags:        tags, Security: sessionOnly,
	}, func(ctx context.Context, in *OpenCaseBody) (*Out[cases.Opened], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		return out(s.cases.Open(ctx, u, cases.OpenInput{RepoID: b.RepoID, Title: b.Title, Description: b.Description, Finding: b.FindingID, Case: b.CaseID}))
	})
	register(a, huma.Operation{
		OperationID: "list-cases", Method: http.MethodGet, Path: "/api/cases",
		Summary: "Open cases and those that ended in the last week, newest first", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, _ *struct{}) (*Out[[]cases.Case], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.cases.List(ctx))
	})
	register(a, huma.Operation{
		OperationID: "get-case", Method: http.MethodGet, Path: "/api/cases/{id}",
		Summary: "A case with its tasks, reviews, decisions and timeline", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[cases.CaseDetail], error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return out(s.cases.Detail(ctx, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "recheck-case", Method: http.MethodPost, Path: "/api/cases/{id}/recheck",
		Summary: "Ask the Auditor to check the case's finding again", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *IDPath) (*Out[cases.Case], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.cases.Recheck(ctx, u, in.ID))
	})
	register(a, huma.Operation{
		OperationID: "close-case", Method: http.MethodPost, Path: "/api/cases/{id}/close",
		Summary: "Close a case nobody should work on any more", Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *CloseCaseBody) (*Out[cases.Case], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		return out(s.cases.Close(ctx, u, in.ID, in.Body.Reason))
	})
	register(a, huma.Operation{
		OperationID: "reset-open-cases", Method: http.MethodPost, Path: "/api/cases/reset-open",
		Summary: "Delete every open case, so Zunft starts fresh ones from the findings",
		Description: "Each open case and what belongs to it — tickets, change sets, runs, decisions, reviews, designs, finding checks — is deleted; findings stay exactly as they are. " +
			"A person must type the case's confirmation words. After the deletion Zunft's automatic fixes (D95) get a fresh case for the still-eligible findings.",
		Tags: tags, Security: sessionOnly,
	}, func(ctx context.Context, in *ResetCasesBody) (*Out[ResetCasesResult], error) {
		u, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		n, err := s.cases.ResetOpen(ctx, u, in.Body.Confirm)
		if err != nil {
			return nil, err
		}
		if n > 0 && s.startFixes != nil {
			if err := s.startFixes(ctx); err != nil && s.log != nil {
				s.log.Warn("cases: start the next fixes after the reset", "err", err)
			}
		}
		return out(ResetCasesResult{Deleted: n}, nil)
	})
}
