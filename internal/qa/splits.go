package qa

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
	"zunft/internal/enum"
	"zunft/internal/organizer"
	"zunft/internal/runs"
)

// Split is the work organizer's job file of a review split into parts (work-organizer.md): the
// plan, each part's QA run and result, the synthesis that merges them, and the cost so far.
type Split struct {
	ID     uuid.UUID        `json:"id"`
	Status enum.SplitStatus `json:"status" enum:"running,done,failed,cancelled"`
	Plan   organizer.Plan   `json:"plan"`
	// Summary is the running summary: what the finished parts found, in a few lines each.
	Summary     string     `json:"summary"`
	Error       string     `json:"error"`
	Parts       []Part     `json:"parts"`
	TokensUsed  int        `json:"tokensUsed" doc:"By all of the split's runs, retries included"`
	TokenBudget int        `json:"tokenBudget"`
	Parallel    int        `json:"parallel" doc:"How many parts run at once"`
	CreatedAt   time.Time  `json:"createdAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
}

type Part struct {
	ID       uuid.UUID       `json:"id"`
	Kind     enum.PartKind   `json:"kind" enum:"part,ocr,synthesis"`
	Title    string          `json:"title"`
	Files    []string        `json:"files"`
	Tokens   int             `json:"tokens" doc:"Estimated tokens of the part's diff"`
	Status   enum.PartStatus `json:"status" enum:"pending,running,done,failed"`
	Attempts int             `json:"attempts"`
	// The latest attempt's run.
	RunID     *uuid.UUID     `json:"runId"`
	RunStatus enum.RunStatus `json:"runStatus"`
	RunTokens int            `json:"runTokens"`
	// A part's review; the synthesis' is the review request's review.
	Result *ReviewInput `json:"result"`
	Error  string       `json:"error"`
}

// maxAttempts: a part whose run fails twice is reported as not covered.
const maxAttempts = 2

var organizerActor = core.Actor{Kind: "system", ID: "organizer", Name: "Work organizer"}

// Limits are the bounds a review plan must keep.
func (s *Service) Limits() organizer.Limits {
	return organizer.Limits{PartTokens: s.cfg.ReviewPartTokens, MaxParts: s.cfg.ReviewMaxParts}
}

// ReviewOCR reports whether the OpenCodeReview pass runs beside QA's review (D134).
func (s *Service) ReviewOCR() bool { return s.cfg.ReviewOCR }

// StartReview starts a review the worker planned: one QA run when the plan has no parts, else a
// split. since is when the review was asked for: if one started since, the call does nothing.
func (s *Service) StartReview(ctx context.Context, reviewRequestID, userID uuid.UUID, since time.Time, plan *organizer.Plan) error {
	return dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if started, err := q.SplitStartedSince(ctx, dbq.SplitStartedSinceParams{ReviewRequestID: reviewRequestID, Since: since}); err != nil || (started != nil && *started) {
			return err
		}
		rr, err := q.GetReviewRequest(ctx, reviewRequestID)
		if err != nil {
			return core.NotFound(err)
		}
		// Asked for by a person, or by a pull request on GitHub (no user).
		by, actor := (*uuid.UUID)(nil), core.GitHubActor()
		if userID != uuid.Nil {
			u, err := q.GetUser(ctx, userID)
			if err != nil {
				return err
			}
			by, actor = &u.ID, core.Actor{Kind: "user", ID: u.ID.String(), Name: u.DisplayName}
		}
		if plan == nil || len(plan.Parts) == 0 {
			_, err := s.insertQARun(ctx, tx, q, by, actor, rr, nil, "")
			return err
		}
		raw, _ := json.Marshal(plan)
		c, err := q.InsertSplit(ctx, dbq.InsertSplitParams{ReviewRequestID: &rr.ID, Status: enum.SplitRunning, Plan: raw, CreatedBy: by})
		if err != nil {
			return err
		}
		for i, p := range plan.Parts {
			if _, err := q.InsertPart(ctx, dbq.InsertPartParams{
				SplitID: c.ID, Idx: int32(i), Kind: enum.PartKindPart, Title: p.Title, Files: p.Files, Tokens: int32(p.Tokens),
			}); err != nil {
				return err
			}
		}
		next := len(plan.Parts)
		if s.cfg.ReviewOCR {
			if _, err := q.InsertPart(ctx, dbq.InsertPartParams{
				SplitID: c.ID, Idx: int32(next), Kind: enum.PartKindOCR, Title: "OpenCodeReview pass of the whole change", Files: []string{}, Tokens: int32(plan.Tokens),
			}); err != nil {
				return err
			}
			next++
		}
		if _, err := q.InsertPart(ctx, dbq.InsertPartParams{
			SplitID: c.ID, Idx: int32(next), Kind: enum.PartKindSynthesis, Title: "Merge the reviews and check how the parts fit together", Files: []string{},
		}); err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, actor, "split.start", c.ID.String(), map[string]any{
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
	return dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if started, err := q.SplitStartedSince(ctx, dbq.SplitStartedSinceParams{ReviewRequestID: reviewRequestID, Since: since}); err != nil || (started != nil && *started) {
			return err
		}
		raw, _ := json.Marshal(plan)
		var by *uuid.UUID
		if userID != uuid.Nil {
			by = &userID
		}
		c, err := q.InsertSplit(ctx, dbq.InsertSplitParams{ReviewRequestID: &reviewRequestID, Status: enum.SplitFailed, Plan: raw, Error: reason, CreatedBy: by})
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, organizerActor, "split.refuse", c.ID.String(), map[string]any{"reason": reason})
	})
}

// SplitOfPart returns the split a part belongs to.
func (s *Service) SplitOfPart(ctx context.Context, partID uuid.UUID) (uuid.UUID, error) {
	t, err := s.q.GetPart(ctx, partID)
	return t.SplitID, err
}

// PartLabel names a split's part for people: "Part 2 of 5, internal/api", or "Synthesis of 5 parts".
func (s *Service) PartLabel(ctx context.Context, partID uuid.UUID) (string, error) {
	t, err := s.q.GetPart(ctx, partID)
	if err != nil {
		return "", err
	}
	parts, err := s.q.ListParts(ctx, t.SplitID)
	if err != nil {
		return "", err
	}
	count := 0 // QA's parts: the OpenCodeReview pass and the synthesis aren't numbered
	for _, p := range parts {
		if p.Kind == enum.PartKindPart {
			count++
		}
	}
	if t.Kind == enum.PartKindSynthesis {
		if count == 1 {
			return "Synthesis of 1 part", nil
		}
		return fmt.Sprintf("Synthesis of %d parts", count), nil
	}
	if t.Kind == enum.PartKindOCR {
		return "OpenCodeReview pass", nil
	}
	return fmt.Sprintf("Part %d of %d, %s", t.Idx+1, count, t.Title), nil
}

// RunningSplits lists the splits still at work, for the worker to advance.
func (s *Service) RunningSplits(ctx context.Context) ([]uuid.UUID, error) {
	return s.q.RunningSplits(ctx)
}

// AdvanceSplit moves a split on after its runs changed: settles finished parts, retries failed
// ones, starts parts up to the parallel limit, then the synthesis, then finishes the split.
func (s *Service) AdvanceSplit(ctx context.Context, id uuid.UUID) error {
	return dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error { return s.advance(ctx, tx, q, id) })
}

func (s *Service) advance(ctx context.Context, tx pgx.Tx, q *dbq.Queries, id uuid.UUID) error {
	c, err := q.LockSplit(ctx, id)
	if err != nil {
		return core.NotFound(err)
	}
	if c.Status != enum.SplitRunning || c.ReviewRequestID == nil {
		return nil
	}
	rr, err := q.GetReviewRequest(ctx, *c.ReviewRequestID)
	if err != nil {
		return err
	}
	parts, err := q.ListParts(ctx, id)
	if err != nil {
		return err
	}
	used, err := q.SplitTokensUsed(ctx, id)
	if err != nil {
		return err
	}
	over := used >= int64(s.cfg.ReviewTokenBudget)

	settle := func(t *dbq.ListPartsRow, status enum.PartStatus, reason string) error {
		t.Status, t.Error = status, reason
		return q.SettlePart(ctx, dbq.SettlePartParams{ID: t.ID, Status: status, Error: reason})
	}
	start := func(t *dbq.ListPartsRow) error {
		harness := ""
		if t.Kind == enum.PartKindOCR {
			harness = runs.HarnessOCR // native open-code-review, no agent (D134)
		}
		r, err := s.insertQARun(ctx, tx, q, c.CreatedBy, organizerActor, rr, &t.ID, harness)
		if err != nil {
			return err
		}
		t.Status, t.RunID, t.Attempts, t.Error = enum.PartRunning, &r.ID, t.Attempts+1, ""
		return q.StartPart(ctx, dbq.StartPartParams{ID: t.ID, RunID: &r.ID})
	}
	retry := func(t *dbq.ListPartsRow, reason string) error {
		if t.Attempts < maxAttempts && !over {
			return start(t)
		}
		return settle(t, enum.PartFailed, reason)
	}

	// Settle the parts whose runs ended.
	for i := range parts {
		t := &parts[i]
		if t.Status != enum.PartRunning || t.RunID == nil {
			continue
		}
		reason := "The run failed."
		if t.RunError != nil && *t.RunError != "" {
			reason = *t.RunError
		}
		switch enum.RunStatus(t.RunStatus) {
		case enum.RunQueued, enum.RunRunning:
		case enum.RunSucceeded:
			submitted := t.Kind.Reviews() && t.Result != nil
			if t.Kind == enum.PartKindSynthesis {
				_, err := q.ReviewForRun(ctx, t.RunID)
				submitted = err == nil
			}
			if submitted {
				err = settle(t, enum.PartDone, "")
			} else {
				err = retry(t, "The run ended without submitting its review.")
			}
		case enum.RunCancelled:
			err = settle(t, enum.PartFailed, reason)
		default:
			err = retry(t, reason)
		}
		if err != nil {
			return err
		}
	}

	// Start parts, up to the parallel limit.
	running := 0
	for _, t := range parts {
		if t.Status == enum.PartRunning {
			running++
		}
	}
	for i := range parts {
		t := &parts[i]
		if !t.Kind.Reviews() || t.Status != enum.PartPending {
			continue
		}
		if over {
			if err := settle(t, enum.PartFailed, "The review's token budget was used up before this part started."); err != nil {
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

	if err := q.UpdateSplitSummary(ctx, dbq.UpdateSplitSummaryParams{ID: id, Summary: runningSummary(parts)}); err != nil {
		return err
	}

	// Once every part ended: the synthesis, then the end.
	var syn *dbq.ListPartsRow
	done := 0
	for i := range parts {
		t := &parts[i]
		switch {
		case t.Kind == enum.PartKindSynthesis:
			syn = t
		case t.Status == enum.PartDone:
			done++
		case t.Status != enum.PartFailed:
			return nil // a part is still pending or running
		}
	}
	if syn == nil {
		return errors.New("split without a synthesis part")
	}
	finish := func(status enum.SplitStatus, reason string) error {
		if err := q.FinishSplit(ctx, dbq.FinishSplitParams{ID: id, Status: status, Error: reason}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, organizerActor, "split."+string(status), id.String(), map[string]any{"tokens": used})
	}
	switch syn.Status {
	case enum.PartPending:
		switch {
		case done == 0:
			return finish(enum.SplitFailed, "No part of the review finished; see the parts' runs.")
		case over:
			if err := s.mergeParts(ctx, q, c, rr, parts, "the review's token budget was used up"); err != nil {
				return err
			}
			return finish(enum.SplitDone, "")
		default:
			return start(syn)
		}
	case enum.PartDone:
		return finish(enum.SplitDone, "")
	case enum.PartFailed:
		if err := s.mergeParts(ctx, q, c, rr, parts, "its run failed: "+syn.Error); err != nil {
			return err
		}
		return finish(enum.SplitDone, "")
	}
	return nil
}

// CancelSplit stops a split and its runs.
func (s *Service) CancelSplit(ctx context.Context, by core.User, id uuid.UUID) error {
	return dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		c, err := q.LockSplit(ctx, id)
		if err != nil {
			return core.NotFound(err)
		}
		if c.Status != enum.SplitRunning {
			return core.Invalid("The review in parts has ended already.")
		}
		reason := "Cancelled by " + by.DisplayName + "."
		if err := q.FinishSplit(ctx, dbq.FinishSplitParams{ID: id, Status: enum.SplitCancelled, Error: reason}); err != nil {
			return err
		}
		ids, err := q.ActiveSplitRuns(ctx, id)
		if err != nil {
			return err
		}
		for _, r := range ids {
			if _, err := q.CancelRun(ctx, dbq.CancelRunParams{ID: r, Error: reason}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "split.cancel", id.String(), nil)
	})
}

// submitPartReview stores what a split's run submits: a part's review in its part, the
// synthesis' as the review request's review.
func (s *Service) submitPartReview(ctx context.Context, run runs.Run, in ReviewInput) (Review, error) {
	out := Review{
		RunID: &run.ID, ReviewRequestID: run.ReviewRequestID, Verdict: in.Verdict, Summary: strings.TrimSpace(in.Summary),
		Comments: in.Comments, MissingTests: in.MissingTests, Uncovered: []string{}, CreatedAt: time.Now(),
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		t, err := q.GetPart(ctx, *run.PartID)
		if err != nil {
			return err
		}
		if t.RunID == nil || *t.RunID != run.ID {
			return core.Forbidden("This run is no longer its part's latest attempt.")
		}
		n, err := q.MarkRunSubmitted(ctx, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return runs.ErrAlreadySubmitted
		}
		out.SplitID = &t.SplitID
		if t.Kind.Reviews() {
			in.Summary = out.Summary
			raw, _ := json.Marshal(in)
			if err := q.SetPartResult(ctx, dbq.SetPartResultParams{ID: t.ID, Result: raw}); err != nil {
				return err
			}
			return core.WriteAudit(ctx, q, run.Actor(), "split.part.submit", t.ID.String(), map[string]any{"verdict": in.Verdict, "comments": len(in.Comments)})
		}
		parts, err := q.ListParts(ctx, t.SplitID)
		if err != nil {
			return err
		}
		out.Uncovered = uncovered(parts)
		comments, _ := json.Marshal(in.Comments)
		missing, _ := json.Marshal(in.MissingTests)
		rv, err := q.InsertReview(ctx, dbq.InsertReviewParams{
			RunID: &run.ID, ReviewRequestID: run.ReviewRequestID, Verdict: in.Verdict, Summary: out.Summary,
			Comments: comments, MissingTests: missing, SplitID: &t.SplitID, Uncovered: out.Uncovered,
		})
		if err != nil {
			return err
		}
		out = ReviewFrom(rv)
		return core.WriteAudit(ctx, q, run.Actor(), "review.submit", rv.ID.String(), map[string]any{"verdict": in.Verdict, "comments": len(in.Comments), "split": t.SplitID.String()})
	})
	return out, err
}

var severityRank = map[string]int{"blocker": 0, "major": 1, "minor": 2, "nit": 3}

// mergeParts writes the review by plain code when the synthesis can't: the parts' reviews as they
// are, most severe comments first. Nothing they found is dropped.
func (s *Service) mergeParts(ctx context.Context, q *dbq.Queries, c dbq.ReviewSplit, rr dbq.ReviewRequest, parts []dbq.ListPartsRow, why string) error {
	verdict := "approve"
	var comments []Comment
	var missing []string
	var summary strings.Builder
	fmt.Fprintf(&summary, "The final check across the parts didn't run (%s), so this review merges the parts' reviews as they are.\n", why)
	count := 0
	for _, t := range parts {
		if t.Kind == enum.PartKindPart {
			count++
		}
	}
	for _, t := range parts {
		r := partResult(t)
		if r == nil || !t.Kind.Reviews() {
			continue
		}
		if t.Kind == enum.PartKindPart {
			fmt.Fprintf(&summary, "\nPart %d of %d (%s): %s\n", t.Idx+1, count, t.Title, r.Summary)
			switch {
			case r.Verdict == "request_changes":
				verdict = "request_changes"
			case r.Verdict == "comment" && verdict == "approve":
				verdict = "comment"
			}
		} else {
			// The OpenCodeReview pass contributes comments only; its verdict never decides the review.
			fmt.Fprintf(&summary, "\nOpenCodeReview pass: %s\n", r.Summary)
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
		ReviewRequestID: &rr.ID, Verdict: verdict, Summary: text, Comments: rawComments, MissingTests: rawMissing,
		SplitID: &c.ID, Uncovered: uncovered(parts),
	})
	if err != nil {
		return err
	}
	return core.WriteAudit(ctx, q, organizerActor, "review.merge", rv.ID.String(), map[string]any{"split": c.ID.String(), "why": why})
}

func partResult(t dbq.ListPartsRow) *ReviewInput {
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
func uncovered(parts []dbq.ListPartsRow) []string {
	out := []string{}
	for _, t := range parts {
		if t.Kind == enum.PartKindPart && t.Status == enum.PartFailed {
			out = append(out, t.Files...)
		}
	}
	return out
}

// runningSummary: what the finished parts found, a few lines each, for the parts after them.
func runningSummary(parts []dbq.ListPartsRow) string {
	var b strings.Builder
	for _, t := range parts {
		r := partResult(t)
		if t.Kind != enum.PartKindPart || t.Status != enum.PartDone || r == nil {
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

func (s *Service) splitFrom(ctx context.Context, c dbq.ReviewSplit) (Split, error) {
	out := Split{
		ID: c.ID, Status: c.Status, Summary: c.Summary, Error: c.Error, Parts: []Part{},
		TokenBudget: s.cfg.ReviewTokenBudget, Parallel: s.cfg.ReviewParallel, CreatedAt: c.CreatedAt, FinishedAt: c.FinishedAt,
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
	parts, err := s.q.ListParts(ctx, c.ID)
	if err != nil {
		return out, err
	}
	for _, t := range parts {
		ct := Part{
			ID: t.ID, Kind: t.Kind, Title: t.Title, Files: t.Files, Tokens: int(t.Tokens), Status: t.Status,
			Attempts: int(t.Attempts), RunID: t.RunID, RunStatus: enum.RunStatus(t.RunStatus), Result: partResult(t), Error: t.Error,
		}
		if ct.Files == nil {
			ct.Files = []string{}
		}
		if t.RunTokens != nil {
			ct.RunTokens = int(*t.RunTokens)
		}
		out.Parts = append(out.Parts, ct)
	}
	used, err := s.q.SplitTokensUsed(ctx, c.ID)
	out.TokensUsed = int(used)
	return out, err
}

// partBriefing fills the prompt of a split part's run and names its template.
func (s *Service) partBriefing(ctx context.Context, run runs.Run, vars map[string]string) (string, error) {
	t, err := s.q.GetPart(ctx, *run.PartID)
	if err != nil {
		return "", err
	}
	c, err := s.q.GetSplit(ctx, t.SplitID)
	if err != nil {
		return "", err
	}
	var plan organizer.Plan
	_ = json.Unmarshal(c.Plan, &plan)
	parts, err := s.q.ListParts(ctx, c.ID)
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

	if t.Kind == enum.PartKindOCR {
		return "ocr.md", nil
	}
	if t.Kind == enum.PartKindPart {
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
	for _, pt := range parts {
		if !pt.Kind.Reviews() {
			continue
		}
		r := partResult(pt)
		if pt.Status != enum.PartDone || r == nil {
			if pt.Kind == enum.PartKindPart {
				missed = append(missed, pt.Files...)
				fmt.Fprintf(&results, "### Part %d, %s: not reviewed\n\n%s\n\n", pt.Idx+1, pt.Title, pt.Error)
			} else {
				fmt.Fprintf(&results, "### The OpenCodeReview pass: not reviewed\n\n%s\n\n", pt.Error)
			}
			continue
		}
		if pt.Kind == enum.PartKindPart {
			fmt.Fprintf(&results, "### Part %d, %s: %s\n\n%s\n", pt.Idx+1, pt.Title, r.Verdict, cut(r.Summary, 2500))
		} else {
			fmt.Fprintf(&results, "### The OpenCodeReview pass: %s\n\n%s\n", r.Verdict, cut(r.Summary, 2500))
		}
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
