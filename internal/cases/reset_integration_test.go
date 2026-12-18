package cases_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/cases"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/qa"
)

// count is how many rows a table holds.
func count(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// reportFinding reports one finding and returns it; each call needs its own detector, because
// reporting a detector resolves its findings that weren't seen again.
func reportFinding(t *testing.T, e env, detector, fingerprint, title string) findings.Finding {
	t.Helper()
	_ = fingerprint
	if _, _, err := e.findings.Report(t.Context(), []string{detector}, &e.repo.ID, []findings.Result{{
		Detector: detector, Fingerprint: fingerprint, Domain: "code", Severity: "high",
		Title: title, Explanation: "The handler never checks X-Signature.",
		Evidence: []findings.Evidence{{Label: "the handler", Path: "internal/webhooks/handler.go", Line: 42, Snippet: "body, _ := io.ReadAll(r.Body)"}},
	}}); err != nil {
		t.Fatal(err)
	}
	open, err := e.findings.OpenInRepo(t.Context(), e.repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range open {
		if f.Title == title {
			return f
		}
	}
	t.Fatalf("finding %q not reported: %+v", title, open)
	return findings.Finding{}
}

// ResetOpen cancels the open cases' runs and deletes the cases and everything belonging to them,
// while findings stay exactly as they are: a finding whose case Zunft had started (still "new")
// becomes a fix candidate again, one a person took on stays acknowledged, and a closed case is
// left alone.
func TestResetOpen(t *testing.T) {
	e := setup(t)
	ctx := t.Context()

	// A person makes a ticket from a finding: the finding is acknowledged with it.
	fA := reportFinding(t, e, "auditor:security", "unsigned webhooks", "webhooks unsigned")
	wiA, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Verify webhook signatures", Finding: &fA.ID, Start: true})
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := e.runs.Runs.Start(ctx, wiA.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Fixed in place."}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: "webhooks"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}

	// Zunft's own fix of another finding (D95): the finding stays "new" because no person took it.
	fB := reportFinding(t, e, "auditor:secrets", "committed secrets", "secrets committed")
	cands, err := e.runs.Engineer.FixCandidates(ctx, 10)
	if err != nil || len(cands) == 0 {
		t.Fatalf("fix candidates = %v, %v", cands, err)
	}
	var cand engineer.FixCandidate
	for _, c := range cands {
		if c.Finding == fB.ID {
			cand = c
		}
	}
	if cand.Finding == uuid.Nil {
		t.Fatalf("finding %s not a fix candidate: %+v", fB.ID, cands)
	}
	if ok, err := e.runs.Engineer.StartFix(ctx, cand, 1); !ok || err != nil {
		t.Fatalf("start fix: %v, %v", ok, err)
	}

	// A review of a person's pull request: its own case.
	if _, err := e.runs.QA.CreateReviewRequest(ctx, e.user, qa.ReviewRequestInput{RepoID: e.other.ID, Title: "Cache exchange rates", Base: "main", Head: "cache"}); err != nil {
		t.Fatal(err)
	}

	// A closed case survives the reset.
	wiClosed, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Closed early", Start: false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.cases.Close(ctx, e.user, wiClosed.CaseID, "Not worth it."); err != nil {
		t.Fatal(err)
	}

	// The acknowledged case's run has a model call; the reset only detaches it, so capacity keeps it.
	if _, err := e.pool.Exec(ctx, `INSERT INTO llm_calls (started_at, client_kind, client_name, priority, endpoint, stream, status, error, queue_wait_ms, ttft_ms, duration_ms, prompt_tokens, output_tokens, slow, limit_at_start, run_id)
		VALUES (now(), 'run', $1, 'normal', 'chat', false, 200, '', 0, NULL, 10, 1, 1, false, 10, $2)`, run.ID.String(), run.ID); err != nil {
		t.Fatal(err)
	}

	wantOpen := 3 // two finding cases and the review's
	if n, err := e.cases.OpenCaseCount(ctx); err != nil || n != wantOpen {
		t.Fatalf("open %d, want %d (%v)", n, wantOpen, err)
	}

	// Wrong confirmation changes nothing; the right one deletes the open cases.
	if _, err := e.cases.ResetOpen(ctx, e.user, "nope"); err == nil {
		t.Fatal("wrong confirmation was accepted")
	} else if perr, ok := errors.AsType[*core.ValidationError](err); !ok {
		t.Fatalf("wrong confirmation: %v", perr)
	}
	n, err := e.cases.ResetOpen(ctx, e.user, cases.ResetConfirm)
	if err != nil || n != wantOpen {
		t.Fatalf("reset: %d, %v", n, err)
	}

	// No open cases remain, the closed one does.
	if remain, err := e.cases.List(ctx); err != nil || len(remain) != 1 || remain[0].Status != enum.CaseClosed || remain[0].ID != wiClosed.CaseID {
		t.Fatalf("remaining cases %d: %+v, %v", len(remain), remain, err)
	}

	// Everything the open cases held is gone: tickets, change sets, runs, reviews, outbox items.
	// The closed case's own ticket stays.
	for _, check := range []struct{ name, q string }{
		{"tickets", `SELECT count(*) FROM work_items WHERE case_id <> $1`},
		{"change sets", `SELECT count(*) FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id WHERE w.case_id <> $1`},
		{"runs", `SELECT count(*) FROM runs`},
		{"finding checks", `SELECT count(*) FROM finding_checks`},
		{"review requests", `SELECT count(*) FROM review_requests`},
		{"reviews", `SELECT count(*) FROM reviews`},
		{"outbox items", `SELECT count(*) FROM outbox_items`},
		{"designs", `SELECT count(*) FROM designs`},
	} {
		var c int
		if strings.Contains(check.q, "$1") {
			c = count(t, e.pool, check.q, wiClosed.CaseID)
		} else {
			c = count(t, e.pool, check.q)
		}
		if c != 0 {
			t.Errorf("%s remain: %d", check.name, c)
		}
	}

	// The findings are untouched: the person's is still acknowledged, Zunft's still new. The new
	// one, whose case is gone, is a fix candidate again; fixes of the acknowledged one stay off.
	if f, err := e.findings.Get(ctx, fA.ID); err != nil || f.Status != enum.FindingAcknowledged || f.Title != "webhooks unsigned" {
		t.Fatalf("the person's finding: %+v, %v", f, err)
	}
	if f, err := e.findings.Get(ctx, fB.ID); err != nil || f.Status != enum.FindingNew {
		t.Fatalf("Zunft's finding: %+v, %v", f, err)
	}
	again, err := e.runs.Engineer.FixCandidates(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(again, func(c engineer.FixCandidate) bool { return c.Finding == fB.ID }) {
		t.Errorf("Zunft's finding not a fix candidate again: %+v", again)
	}
	if slices.ContainsFunc(again, func(c engineer.FixCandidate) bool { return c.Finding == fA.ID }) {
		t.Error("the acknowledged finding is a fix candidate")
	}

	// The model call stays, only its link to the deleted run is gone.
	if c := count(t, e.pool, `SELECT count(*) FROM llm_calls WHERE run_id = $1`, run.ID); c != 0 {
		t.Errorf("a model call still names the deleted run: %d", c)
	}
	if c := count(t, e.pool, `SELECT count(*) FROM llm_calls WHERE client_name = $1`, run.ID.String()); c != 1 {
		t.Errorf("the model call itself is gone: %d", c)
	}

	// The reset is written to the audit log.
	if c := count(t, e.pool, `SELECT count(*) FROM audit_log WHERE action = 'case.reset'`); c != 1 {
		t.Errorf("audit entries for case.reset: %d", c)
	}

	// A fresh case from the same finding can be opened again.
	if f, err := e.findings.Get(ctx, fB.ID); err == nil {
		if _, err := e.cases.Open(ctx, e.user, cases.OpenInput{RepoID: e.repo.ID, Title: "Fix " + f.Title, Finding: &f.ID}); err != nil {
			t.Fatalf("open again: %v", err)
		}
	} else {
		t.Fatal(err)
	}
	if c := count(t, e.pool, `SELECT count(*) FROM cases WHERE status = 'open'`); c != 1 {
		t.Errorf("open cases after a fresh open: %d", c)
	}
}
