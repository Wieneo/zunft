package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Checking a finding again (D104): a finding's case ends only once the Auditor no longer sees the
// finding. When everything in the case is done, a narrow Auditor run reads the finding's places at
// the default branch's newest commit and says whether it still holds; when it doesn't, the
// finding is resolved.

// FindingCheck is one check of a case's finding.
type FindingCheck struct {
	ID         uuid.UUID  `json:"id"`
	CaseID     uuid.UUID  `json:"caseId"`
	FindingID  uuid.UUID  `json:"findingId"`
	Status     string     `json:"status" enum:"checking,resolved,holds,failed" doc:"resolved: the finding is gone; holds: the Auditor still sees it"`
	Reason     string     `json:"reason"`
	Path       string     `json:"path" doc:"Where it still holds"`
	Line       int        `json:"line"`
	Quote      string     `json:"quote"`
	CreatedBy  string     `json:"createdBy" doc:"Who asked for it; empty when Zunft did, once the case's work was done"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	Run        *Run       `json:"run"`
}

// FindingCheckInput is the submit_check tool's input.
type FindingCheckInput struct {
	Holds  bool   `json:"holds" jsonschema:"true when the finding still holds, false when it's fixed"`
	Reason string `json:"reason" jsonschema:"what you saw, 10 to 1000 characters: where it's fixed and how, or why it still holds"`
	Path   string `json:"path,omitempty" jsonschema:"when it holds: the file where it still does"`
	Line   int    `json:"line,omitempty" jsonschema:"when it holds: the line"`
	Quote  string `json:"quote,omitempty" jsonschema:"when it holds: the text on that line, copied exactly"`
}

// StartFindingCheck starts the Auditor on one check of a case's finding; by is nil when Zunft
// starts it on its own.
func (s *Service) StartFindingCheck(ctx context.Context, by *core.User, caseID, findingID uuid.UUID) (FindingCheck, error) {
	if s.roleOff("auditor") {
		return FindingCheck{}, s.offErr("auditor")
	}
	var id uuid.UUID
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		f, err := q.FindingForCheck(ctx, findingID)
		if err != nil {
			return notFound(err)
		}
		if f.RepoID == nil {
			return core.Invalid("The finding isn't about a repository.")
		}
		if f.Status != "new" && f.Status != "acknowledged" {
			return core.Invalid("The finding isn't open any more.")
		}
		var who *uuid.UUID
		actor := core.SystemActor()
		if by != nil {
			who, actor = &by.ID, core.UserActor(*by)
		}
		c, err := q.InsertFindingCheck(ctx, dbq.InsertFindingCheckParams{CaseID: caseID, FindingID: findingID, CreatedBy: who})
		if err != nil {
			return err
		}
		id = c.ID
		r, err := q.InsertRun(ctx, dbq.InsertRunParams{
			Role: "auditor", RepoID: *f.RepoID, TokenBudget: int32(s.cfg.TokenBudget), Backend: s.cfg.Backend, Harness: s.cfg.Harness,
			CreatedBy: who, TimeLimitSeconds: int32(s.cfg.AuditTimeout.Seconds()),
		})
		if err != nil {
			return err
		}
		if err := q.SetRunFindingCheck(ctx, dbq.SetRunFindingCheckParams{ID: r.ID, FindingCheckID: &c.ID}); err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, actor, "finding.check", findingID.String(), map[string]any{"case": caseID.String(), "run": r.ID.String()}); err != nil {
			return err
		}
		return s.queue.EnqueueRun(ctx, tx, r.ID)
	})
	if err != nil {
		return FindingCheck{}, err
	}
	return s.findingCheck(ctx, id)
}

func (s *Service) findingCheck(ctx context.Context, id uuid.UUID) (FindingCheck, error) {
	c, err := s.q.GetFindingCheck(ctx, id)
	if err != nil {
		return FindingCheck{}, notFound(err)
	}
	return s.findingCheckFrom(ctx, c)
}

func (s *Service) findingCheckFrom(ctx context.Context, c dbq.FindingCheck) (FindingCheck, error) {
	out := FindingCheck{
		ID: c.ID, CaseID: c.CaseID, FindingID: c.FindingID, Status: c.Status, Reason: c.Reason, Path: c.Path, Line: int(c.Line),
		Quote: c.Quote, CreatedAt: c.CreatedAt, FinishedAt: c.FinishedAt,
	}
	if c.CreatedBy != nil {
		out.CreatedBy, _ = s.q.UserDisplayName(ctx, *c.CreatedBy)
	}
	rs, err := s.q.RunsForFindingCheck(ctx, &c.ID)
	if err != nil {
		return out, err
	}
	if len(rs) > 0 {
		r := runFrom(rs[0])
		out.Run = &r
	}
	return out, nil
}

// LatestFindingCheck returns a case's newest check of its finding, or nil.
func (s *Service) LatestFindingCheck(ctx context.Context, caseID uuid.UUID) (*FindingCheck, error) {
	c, err := s.q.LatestFindingCheck(ctx, caseID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := s.findingCheckFrom(ctx, c)
	return &out, err
}

// FindingChecks lists a case's checks of its finding, newest first.
func (s *Service) FindingChecks(ctx context.Context, caseID uuid.UUID) ([]FindingCheck, error) {
	cs, err := s.q.FindingChecksForCase(ctx, caseID)
	if err != nil {
		return nil, err
	}
	out := make([]FindingCheck, 0, len(cs))
	for _, c := range cs {
		fc, err := s.findingCheckFrom(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, fc)
	}
	return out, nil
}

// SubmitFindingCheck records what a check run saw. When the finding is gone, it's resolved.
func (s *Service) SubmitFindingCheck(ctx context.Context, run Run, in FindingCheckInput) (FindingCheck, error) {
	if run.Role != "auditor" || run.FindingCheckID == nil {
		return FindingCheck{}, core.Forbidden("Only a check of a finding submits one.")
	}
	in.Reason, in.Path, in.Quote = strings.TrimSpace(in.Reason), strings.TrimSpace(in.Path), strings.TrimSpace(in.Quote)
	var p []string
	if n := len(in.Reason); n < 10 || n > 1000 {
		p = append(p, "reason must be 10 to 1000 characters")
	}
	if in.Holds && (in.Path == "" || in.Line < 1 || len(in.Quote) < 6 || len(in.Quote) > 300) {
		p = append(p, "when it holds, give path, line (1 or more) and quote: the text on that line, 6 to 300 characters")
	}
	if len(p) > 0 {
		return FindingCheck{}, core.Invalid("Fix these and submit again: " + strings.Join(p, "; ") + ".")
	}
	status := "resolved"
	if in.Holds {
		status = "holds"
	} else {
		in.Path, in.Line, in.Quote = "", 0, ""
	}
	err := s.inTx(ctx, func(_ pgx.Tx, q *dbq.Queries) error {
		n, err := q.MarkRunSubmitted(ctx, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrAlreadySubmitted
		}
		c, err := q.FinishFindingCheck(ctx, dbq.FinishFindingCheckParams{
			ID: *run.FindingCheckID, Status: status, Reason: in.Reason, Path: in.Path, Line: int32(in.Line), Quote: in.Quote,
		})
		if err != nil {
			return err
		}
		if !in.Holds {
			if _, err := q.ResolveFinding(ctx, dbq.ResolveFindingParams{
				ID: c.FindingID, RepoID: &run.RepoID, RunID: &run.ID, Reason: "Checked again once its case's work was done: " + in.Reason,
			}); err != nil {
				return err
			}
		}
		return core.WriteAudit(ctx, q, run.Actor(), "finding.checked", c.FindingID.String(), map[string]any{"holds": in.Holds, "case": c.CaseID.String()})
	})
	if err != nil {
		return FindingCheck{}, err
	}
	return s.findingCheck(ctx, *run.FindingCheckID)
}

// FindingCheckRunEnded marks a check failed when its run ended without saying.
func (s *Service) FindingCheckRunEnded(ctx context.Context, run Run) error {
	if run.FindingCheckID == nil {
		return nil
	}
	reason := "The Auditor's run ended without saying whether the finding still holds."
	if run.Error != "" {
		reason += " " + run.Error
	}
	_, err := s.q.FailFindingCheck(ctx, dbq.FailFindingCheckParams{ID: *run.FindingCheckID, Reason: reason})
	return err
}

// findingCheckBriefing fills a check run's briefing: the finding with its places, and what the
// case changed.
func (s *Service) findingCheckBriefing(ctx context.Context, run Run, repo Repo, b *Briefing, vars map[string]string) error {
	c, err := s.q.GetFindingCheck(ctx, *run.FindingCheckID)
	if err != nil {
		return err
	}
	f, err := s.q.FindingForCheck(ctx, c.FindingID)
	if err != nil {
		return err
	}
	b.Base, b.Head, b.Title = repo.DefaultBranch, repo.DefaultBranch, "Check again: "+f.Title
	vars["Title"], vars["Severity"], vars["Explanation"], vars["Fix"] = f.Title, f.Severity, f.Explanation, f.Fix
	vars["DefaultBranch"] = repo.DefaultBranch
	var ev []struct {
		Label   string `json:"label"`
		Path    string `json:"path"`
		Line    int    `json:"line"`
		Snippet string `json:"snippet"`
	}
	_ = json.Unmarshal(f.Evidence, &ev)
	var places []string
	for _, e := range ev {
		if e.Path == "" {
			continue
		}
		at := e.Path
		if e.Line > 0 {
			at = fmt.Sprintf("%s:%d", e.Path, e.Line)
		}
		line := fmt.Sprintf("- `%s`: %s", at, e.Label)
		if sn := strings.TrimSpace(e.Snippet); sn != "" {
			line += "\n\n  ```\n  " + strings.ReplaceAll(clipText(sn, 1500), "\n", "\n  ") + "\n  ```"
		}
		places = append(places, line)
	}
	vars["Places"] = strings.Join(places, "\n")
	wis, err := s.q.WorkItemsForCase(ctx, c.CaseID)
	if err != nil {
		return err
	}
	var work []string
	for _, w := range wis {
		line := "- " + w.Title
		if pr, err := s.q.PullRequestForWorkItem(ctx, &w.ID); err == nil {
			line += fmt.Sprintf(" (pull request #%d, %s)", pr.Number, pr.State)
		}
		work = append(work, line)
	}
	vars["Work"] = strings.Join(work, "\n")
	b.Reminder = fmt.Sprintf(`You haven't said yet whether the finding still holds. Call the %[1]ssubmit_check tool now, once. Its arguments look like this: {"holds": false, "reason": "The handler checks the signature before parsing (internal/webhooks/handler.go:44)."}, or, when it still holds: {"holds": true, "reason": "Why it still holds.", "path": "internal/webhooks/handler.go", "line": 42, "quote": "body, _ := io.ReadAll(r.Body)"}.`, crushToolPrefix)
	return nil
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
