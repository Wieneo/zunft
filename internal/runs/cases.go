package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/organizer"
)

// Case is the work organizer's case file of a review split into parts (work-organizer.md): the
// plan, each part's QA run and result, the synthesis that merges them, and the cost so far.
type Case struct {
	ID     uuid.UUID      `json:"id"`
	Status string         `json:"status" enum:"running,done,failed,cancelled"`
	Plan   organizer.Plan `json:"plan"`
	// Summary is the running summary: what the finished parts found, in a few lines each.
	Summary     string     `json:"summary"`
	Error       string     `json:"error"`
	Tasks       []CaseTask `json:"tasks"`
	TokensUsed  int        `json:"tokensUsed" doc:"By all of the case's runs, retries included"`
	TokenBudget int        `json:"tokenBudget"`
	Parallel    int        `json:"parallel" doc:"How many parts run at once"`
	CreatedAt   time.Time  `json:"createdAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
}

type CaseTask struct {
	ID       uuid.UUID `json:"id"`
	Kind     string    `json:"kind" enum:"part,synthesis"`
	Title    string    `json:"title"`
	Files    []string  `json:"files"`
	Tokens   int       `json:"tokens" doc:"Estimated tokens of the part's diff"`
	Status   string    `json:"status" enum:"pending,running,done,failed"`
	Attempts int       `json:"attempts"`
	// The latest attempt's run.
	RunID     *uuid.UUID `json:"runId"`
	RunStatus string     `json:"runStatus"`
	RunTokens int        `json:"runTokens"`
	// A part's review; the synthesis' is the review request's review.
	Result *ReviewInput `json:"result"`
	Error  string       `json:"error"`
}

// maxAttempts: a task whose run fails twice is reported as not covered.
const maxAttempts = 2

var organizerActor = core.Actor{Kind: "system", ID: "organizer", Name: "Work organizer"}

// pullActor starts reviews of pull requests on GitHub (step 5b).
var pullActor = core.Actor{Kind: "system", ID: "github", Name: "GitHub"}

// Limits are the bounds a review plan must keep.
func (s *Service) Limits() organizer.Limits {
	return organizer.Limits{PartTokens: s.cfg.ReviewPartTokens, MaxParts: s.cfg.ReviewMaxParts}
}

// StartReview starts a review the worker planned: one QA run when the plan has no parts, else a
// case. since is when the review was asked for: if one started since, the call does nothing.
func (s *Service) StartReview(ctx context.Context, reviewRequestID, userID uuid.UUID, since time.Time, plan *organizer.Plan) error {
	return s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		if started, err := q.CaseStartedSince(ctx, dbq.CaseStartedSinceParams{ReviewRequestID: reviewRequestID, Since: since}); err != nil || (started != nil && *started) {
			return err
		}
		rr, err := q.GetReviewRequest(ctx, reviewRequestID)
		if err != nil {
			return notFound(err)
		}
		// Asked for by a person, or by a pull request on GitHub (no user).
		by, actor := (*uuid.UUID)(nil), pullActor
		if userID != uuid.Nil {
			u, err := q.GetUser(ctx, userID)
			if err != nil {
				return err
			}
			by, actor = &u.ID, core.Actor{Kind: "user", ID: u.ID.String(), Name: u.DisplayName}
		}
		if plan == nil || len(plan.Parts) == 0 {
			_, err := s.insertQARun(ctx, tx, q, by, actor, rr, nil)
			return err
		}
		raw, _ := json.Marshal(plan)
		c, err := q.InsertCase(ctx, dbq.InsertCaseParams{ReviewRequestID: &rr.ID, Status: "running", Plan: raw, CreatedBy: by})
		if err != nil {
			return err
		}
		for i, p := range plan.Parts {
			if _, err := q.InsertCaseTask(ctx, dbq.InsertCaseTaskParams{
				CaseID: c.ID, Idx: int32(i), Kind: "part", Title: p.Title, Files: p.Files, Tokens: int32(p.Tokens),
			}); err != nil {
				return err
			}
		}
		if _, err := q.InsertCaseTask(ctx, dbq.InsertCaseTaskParams{
			CaseID: c.ID, Idx: int32(len(plan.Parts)), Kind: "synthesis", Title: "Merge the parts' reviews and check how the parts fit together", Files: []string{},
		}); err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, actor, "case.start", c.ID.String(), map[string]any{
			"reviewRequest": rr.ID.String(), "parts": len(plan.Parts), "tokens": plan.Tokens,
		}); err != nil {
			return err
		}
		return s.advance(ctx, tx, q, c.ID)
	})
}

// RefuseReview records a review that can't be done, e.g. a change too large even for parts, so
// the review request says why.
func (s *Service) RefuseReview(ctx context.Context, reviewRequestID, userID uuid.UUID, since time.Time, plan organizer.Plan, reason string) error {
	return s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		if started, err := q.CaseStartedSince(ctx, dbq.CaseStartedSinceParams{ReviewRequestID: reviewRequestID, Since: since}); err != nil || (started != nil && *started) {
			return err
		}
		raw, _ := json.Marshal(plan)
		var by *uuid.UUID
		if userID != uuid.Nil {
			by = &userID
		}
		c, err := q.InsertCase(ctx, dbq.InsertCaseParams{ReviewRequestID: &reviewRequestID, Status: "failed", Plan: raw, Error: reason, CreatedBy: by})
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, organizerActor, "case.refuse", c.ID.String(), map[string]any{"reason": reason})
	})
}

// CaseOfTask returns the case a task belongs to.
func (s *Service) CaseOfTask(ctx context.Context, taskID uuid.UUID) (uuid.UUID, error) {
	t, err := s.q.GetCaseTask(ctx, taskID)
	return t.CaseID, err
}

// TaskLabel names a case's task for people: "Part 2 of 5, internal/api", or "Synthesis of 5 parts".
func (s *Service) TaskLabel(ctx context.Context, taskID uuid.UUID) (string, error) {
	t, err := s.q.GetCaseTask(ctx, taskID)
	if err != nil {
		return "", err
	}
	tasks, err := s.q.ListCaseTasks(ctx, t.CaseID)
	if err != nil {
		return "", err
	}
	parts := len(tasks) - 1
	if t.Kind == "synthesis" {
		return fmt.Sprintf("Synthesis of %d parts", parts), nil
	}
	return fmt.Sprintf("Part %d of %d, %s", t.Idx+1, parts, t.Title), nil
}

// RunningCases lists the cases still at work, for the worker to advance.
func (s *Service) RunningCases(ctx context.Context) ([]uuid.UUID, error) {
	return s.q.RunningCases(ctx)
}

// AdvanceCase moves a case on after its runs changed: settles finished tasks, retries failed
// ones, starts parts up to the parallel limit, then the synthesis, then finishes the case.
func (s *Service) AdvanceCase(ctx context.Context, id uuid.UUID) error {
	return s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error { return s.advance(ctx, tx, q, id) })
}

func (s *Service) advance(ctx context.Context, tx pgx.Tx, q *dbq.Queries, id uuid.UUID) error {
	c, err := q.LockCase(ctx, id)
	if err != nil {
		return notFound(err)
	}
	if c.Status != "running" || c.ReviewRequestID == nil {
		return nil
	}
	rr, err := q.GetReviewRequest(ctx, *c.ReviewRequestID)
	if err != nil {
		return err
	}
	tasks, err := q.ListCaseTasks(ctx, id)
	if err != nil {
		return err
	}
	used, err := q.CaseTokensUsed(ctx, id)
	if err != nil {
		return err
	}
	over := used >= int64(s.cfg.CaseTokenBudget)

	settle := func(t *dbq.ListCaseTasksRow, status, reason string) error {
		t.Status, t.Error = status, reason
		return q.SettleCaseTask(ctx, dbq.SettleCaseTaskParams{ID: t.ID, Status: status, Error: reason})
	}
	start := func(t *dbq.ListCaseTasksRow) error {
		r, err := s.insertQARun(ctx, tx, q, c.CreatedBy, organizerActor, rr, &t.ID)
		if err != nil {
			return err
		}
		t.Status, t.RunID, t.Attempts, t.Error = "running", &r.ID, t.Attempts+1, ""
		return q.StartCaseTask(ctx, dbq.StartCaseTaskParams{ID: t.ID, RunID: &r.ID})
	}
	retry := func(t *dbq.ListCaseTasksRow, reason string) error {
		if t.Attempts < maxAttempts && !over {
			return start(t)
		}
		return settle(t, "failed", reason)
	}

	// Settle the tasks whose runs ended.
	for i := range tasks {
		t := &tasks[i]
		if t.Status != "running" || t.RunID == nil {
			continue
		}
		reason := "The run failed."
		if t.RunError != nil && *t.RunError != "" {
			reason = *t.RunError
		}
		switch status := deref(t.RunStatus); status {
		case "queued", "running":
		case "succeeded":
			submitted := t.Kind == "part" && t.Result != nil
			if t.Kind == "synthesis" {
				_, err := q.ReviewForRun(ctx, t.RunID)
				submitted = err == nil
			}
			if submitted {
				err = settle(t, "done", "")
			} else {
				err = retry(t, "The run ended without submitting its review.")
			}
		case "cancelled":
			err = settle(t, "failed", reason)
		default:
			err = retry(t, reason)
		}
		if err != nil {
			return err
		}
	}

	// Start parts, up to the parallel limit.
	running := 0
	for _, t := range tasks {
		if t.Status == "running" {
			running++
		}
	}
	for i := range tasks {
		t := &tasks[i]
		if t.Kind != "part" || t.Status != "pending" {
			continue
		}
		if over {
			if err := settle(t, "failed", "The case's token budget was used up before this part started."); err != nil {
				return err
			}
			continue
		}
		if running >= s.cfg.ReviewParallel {
			break
		}
		if err := start(t); err != nil {
			return err
		}
		running++
	}

	if err := q.UpdateCaseSummary(ctx, dbq.UpdateCaseSummaryParams{ID: id, Summary: runningSummary(tasks)}); err != nil {
		return err
	}

	// Once every part ended: the synthesis, then the end.
	var syn *dbq.ListCaseTasksRow
	done := 0
	for i := range tasks {
		t := &tasks[i]
		switch {
		case t.Kind == "synthesis":
			syn = t
		case t.Status == "done":
			done++
		case t.Status != "failed":
			return nil // a part is still pending or running
		}
	}
	if syn == nil {
		return errors.New("case without a synthesis task")
	}
	finish := func(status, reason string) error {
		if err := q.FinishCase(ctx, dbq.FinishCaseParams{ID: id, Status: status, Error: reason}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, organizerActor, "case."+status, id.String(), map[string]any{"tokens": used})
	}
	switch syn.Status {
	case "pending":
		switch {
		case done == 0:
			return finish("failed", "No part of the review finished; see the parts' runs.")
		case over:
			if err := s.mergeParts(ctx, q, c, rr, tasks, "the case's token budget was used up"); err != nil {
				return err
			}
			return finish("done", "")
		default:
			return start(syn)
		}
	case "done":
		return finish("done", "")
	case "failed":
		if err := s.mergeParts(ctx, q, c, rr, tasks, "its run failed: "+syn.Error); err != nil {
			return err
		}
		return finish("done", "")
	}
	return nil
}

// CancelCase stops a case and its runs.
func (s *Service) CancelCase(ctx context.Context, by core.User, id uuid.UUID) error {
	return s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		c, err := q.LockCase(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if c.Status != "running" {
			return core.Invalid("The review in parts has ended already.")
		}
		reason := "Cancelled by " + by.DisplayName + "."
		if err := q.FinishCase(ctx, dbq.FinishCaseParams{ID: id, Status: "cancelled", Error: reason}); err != nil {
			return err
		}
		ids, err := q.ActiveCaseRuns(ctx, id)
		if err != nil {
			return err
		}
		for _, r := range ids {
			if _, err := q.CancelRun(ctx, dbq.CancelRunParams{ID: r, Error: reason}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "case.cancel", id.String(), nil)
	})
}

// submitCaseReview stores what a case's run submits: a part's review in its task, the
// synthesis' as the review request's review.
func (s *Service) submitCaseReview(ctx context.Context, run Run, in ReviewInput) (Review, error) {
	out := Review{
		RunID: &run.ID, ReviewRequestID: *run.ReviewRequestID, Verdict: in.Verdict, Summary: strings.TrimSpace(in.Summary),
		Comments: in.Comments, MissingTests: in.MissingTests, Uncovered: []string{}, CreatedAt: time.Now(),
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		t, err := q.GetCaseTask(ctx, *run.CaseTaskID)
		if err != nil {
			return err
		}
		if t.RunID == nil || *t.RunID != run.ID {
			return core.Forbidden("This run is no longer its task's latest attempt.")
		}
		n, err := q.MarkRunSubmitted(ctx, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrAlreadySubmitted
		}
		out.CaseID = &t.CaseID
		if t.Kind == "part" {
			in.Summary = out.Summary
			raw, _ := json.Marshal(in)
			if err := q.SetCaseTaskResult(ctx, dbq.SetCaseTaskResultParams{ID: t.ID, Result: raw}); err != nil {
				return err
			}
			return core.WriteAudit(ctx, q, run.Actor(), "case.part.submit", t.ID.String(), map[string]any{"verdict": in.Verdict, "comments": len(in.Comments)})
		}
		tasks, err := q.ListCaseTasks(ctx, t.CaseID)
		if err != nil {
			return err
		}
		out.Uncovered = uncovered(tasks)
		comments, _ := json.Marshal(in.Comments)
		missing, _ := json.Marshal(in.MissingTests)
		rv, err := q.InsertReview(ctx, dbq.InsertReviewParams{
			RunID: &run.ID, ReviewRequestID: *run.ReviewRequestID, Verdict: in.Verdict, Summary: out.Summary,
			Comments: comments, MissingTests: missing, CaseID: &t.CaseID, Uncovered: out.Uncovered,
		})
		if err != nil {
			return err
		}
		out = reviewFrom(rv)
		return core.WriteAudit(ctx, q, run.Actor(), "review.submit", rv.ID.String(), map[string]any{"verdict": in.Verdict, "comments": len(in.Comments), "case": t.CaseID.String()})
	})
	return out, err
}

var severityRank = map[string]int{"blocker": 0, "major": 1, "minor": 2, "nit": 3}

// mergeParts writes the review by plain code when the synthesis can't: the parts' reviews as they
// are, most severe comments first. Nothing they found is dropped.
func (s *Service) mergeParts(ctx context.Context, q *dbq.Queries, c dbq.Case, rr dbq.ReviewRequest, tasks []dbq.ListCaseTasksRow, why string) error {
	verdict := "approve"
	var comments []Comment
	var missing []string
	var summary strings.Builder
	fmt.Fprintf(&summary, "The final check across the parts didn't run (%s), so this review merges the parts' reviews as they are.\n", why)
	parts := 0
	for _, t := range tasks {
		if t.Kind == "part" {
			parts++
		}
	}
	for _, t := range tasks {
		r := taskResult(t)
		if t.Kind != "part" || r == nil {
			continue
		}
		fmt.Fprintf(&summary, "\nPart %d of %d (%s): %s\n", t.Idx+1, parts, t.Title, r.Summary)
		switch {
		case r.Verdict == "request_changes":
			verdict = "request_changes"
		case r.Verdict == "comment" && verdict == "approve":
			verdict = "comment"
		}
		comments = append(comments, r.Comments...)
		for _, m := range r.MissingTests {
			if !slices.Contains(missing, m) {
				missing = append(missing, m)
			}
		}
	}
	slices.SortStableFunc(comments, func(a, b Comment) int { return severityRank[a.Severity] - severityRank[b.Severity] })
	if len(comments) > 0 && verdict == "approve" {
		verdict = "comment"
	}
	if comments == nil {
		comments = []Comment{}
	}
	if missing == nil {
		missing = []string{}
	}
	rawComments, _ := json.Marshal(comments)
	rawMissing, _ := json.Marshal(missing)
	text := strings.TrimSpace(summary.String())
	if len(text) > 20000 {
		text = text[:20000] + "…"
	}
	rv, err := q.InsertReview(ctx, dbq.InsertReviewParams{
		ReviewRequestID: rr.ID, Verdict: verdict, Summary: text, Comments: rawComments, MissingTests: rawMissing,
		CaseID: &c.ID, Uncovered: uncovered(tasks),
	})
	if err != nil {
		return err
	}
	return core.WriteAudit(ctx, q, organizerActor, "review.merge", rv.ID.String(), map[string]any{"case": c.ID.String(), "why": why})
}

func taskResult(t dbq.ListCaseTasksRow) *ReviewInput {
	if t.Result == nil {
		return nil
	}
	var r ReviewInput
	if json.Unmarshal(t.Result, &r) != nil {
		return nil
	}
	return &r
}

// uncovered: the files of the parts that failed.
func uncovered(tasks []dbq.ListCaseTasksRow) []string {
	out := []string{}
	for _, t := range tasks {
		if t.Kind == "part" && t.Status == "failed" {
			out = append(out, t.Files...)
		}
	}
	return out
}

// runningSummary: what the finished parts found, a few lines each, for the parts after them.
func runningSummary(tasks []dbq.ListCaseTasksRow) string {
	var b strings.Builder
	for _, t := range tasks {
		r := taskResult(t)
		if t.Kind != "part" || t.Status != "done" || r == nil {
			continue
		}
		fmt.Fprintf(&b, "Part %d (%s): %s\n", t.Idx+1, t.Title, cut(r.Summary, 600))
	}
	return strings.TrimSpace(b.String())
}

func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.TrimSpace(s[:n]) + "…"
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (s *Service) caseFrom(ctx context.Context, c dbq.Case) (Case, error) {
	out := Case{
		ID: c.ID, Status: c.Status, Summary: c.Summary, Error: c.Error, Tasks: []CaseTask{},
		TokenBudget: s.cfg.CaseTokenBudget, Parallel: s.cfg.ReviewParallel, CreatedAt: c.CreatedAt, FinishedAt: c.FinishedAt,
	}
	_ = json.Unmarshal(c.Plan, &out.Plan)
	if out.Plan.Files == nil {
		out.Plan.Files = []organizer.ChangedFile{}
	}
	if out.Plan.Skipped == nil {
		out.Plan.Skipped = []string{}
	}
	if out.Plan.Parts == nil {
		out.Plan.Parts = []organizer.PlanPart{}
	}
	tasks, err := s.q.ListCaseTasks(ctx, c.ID)
	if err != nil {
		return out, err
	}
	for _, t := range tasks {
		ct := CaseTask{
			ID: t.ID, Kind: t.Kind, Title: t.Title, Files: t.Files, Tokens: int(t.Tokens), Status: t.Status,
			Attempts: int(t.Attempts), RunID: t.RunID, RunStatus: deref(t.RunStatus), Result: taskResult(t), Error: t.Error,
		}
		if ct.Files == nil {
			ct.Files = []string{}
		}
		if t.RunTokens != nil {
			ct.RunTokens = int(*t.RunTokens)
		}
		out.Tasks = append(out.Tasks, ct)
	}
	used, err := s.q.CaseTokensUsed(ctx, c.ID)
	out.TokensUsed = int(used)
	return out, err
}

// caseBriefing fills the prompt of a case task's run and names its template.
func (s *Service) caseBriefing(ctx context.Context, run Run, vars map[string]string) (string, error) {
	t, err := s.q.GetCaseTask(ctx, *run.CaseTaskID)
	if err != nil {
		return "", err
	}
	c, err := s.q.GetCase(ctx, t.CaseID)
	if err != nil {
		return "", err
	}
	var plan organizer.Plan
	_ = json.Unmarshal(c.Plan, &plan)
	tasks, err := s.q.ListCaseTasks(ctx, c.ID)
	if err != nil {
		return "", err
	}
	stats := map[string]organizer.ChangedFile{}
	for _, f := range plan.Files {
		stats[f.Path] = f
	}
	fileLine := func(p string) string {
		f := stats[p]
		if f.Binary {
			return "- " + p + " (binary)"
		}
		return fmt.Sprintf("- %s (+%d −%d)", p, f.Added, f.Deleted)
	}
	var overview strings.Builder
	lines := 0
	for i, p := range plan.Parts {
		fmt.Fprintf(&overview, "Part %d, %s:\n", i+1, p.Title)
		for _, f := range p.Files {
			if lines++; lines > 300 {
				break
			}
			overview.WriteString(fileLine(f) + "\n")
		}
	}
	if lines > 300 {
		fmt.Fprintf(&overview, "… and %d more files.\n", lines-300)
	}
	vars["Parts"] = fmt.Sprint(len(plan.Parts))
	vars["Overview"] = strings.TrimSpace(overview.String())
	if len(plan.Skipped) > 0 {
		vars["Skipped"] = strings.Join(plan.Skipped, ", ")
	}

	if t.Kind == "part" {
		var files []string
		for _, f := range t.Files {
			files = append(files, fileLine(f))
		}
		vars["Part"], vars["PartTitle"], vars["Files"] = fmt.Sprint(t.Idx+1), t.Title, strings.Join(files, "\n")
		vars["SoFar"] = c.Summary
		return "qa-part.md", nil
	}

	var results strings.Builder
	var missed []string
	for _, pt := range tasks {
		if pt.Kind != "part" {
			continue
		}
		r := taskResult(pt)
		if pt.Status != "done" || r == nil {
			missed = append(missed, pt.Files...)
			fmt.Fprintf(&results, "### Part %d, %s: not reviewed\n\n%s\n\n", pt.Idx+1, pt.Title, pt.Error)
			continue
		}
		fmt.Fprintf(&results, "### Part %d, %s: %s\n\n%s\n", pt.Idx+1, pt.Title, r.Verdict, cut(r.Summary, 2500))
		if len(r.Comments) > 0 {
			results.WriteString("\nComments:\n")
			for _, cm := range r.Comments {
				fmt.Fprintf(&results, "- %s:%d [%s] %s\n", cm.Path, cm.Line, cm.Severity, cut(cm.Body, 800))
			}
		}
		if len(r.MissingTests) > 0 {
			results.WriteString("\nMissing tests:\n")
			for _, m := range r.MissingTests {
				results.WriteString("- " + cut(m, 300) + "\n")
			}
		}
		results.WriteString("\n")
	}
	vars["Results"] = strings.TrimSpace(results.String())
	if len(missed) > 0 {
		vars["Uncovered"] = strings.Join(missed, ", ")
	}
	return "qa-synthesis.md", nil
}
