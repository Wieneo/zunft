package runs_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/runs"
)

// fail starts a run and ends it failed, as if it had ended hours ago.
func (e *env) fail(t *testing.T, id uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	if _, _, err := e.svc.Runs.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.Finish(ctx, id, "failed", "The model went away."); err != nil {
		t.Fatal(err)
	}
	e.endedAgo(t, id)
}

func (e *env) endedAgo(t *testing.T, id uuid.UUID) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), "UPDATE runs SET finished_at = now() - interval '2 hours' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
}

func (e *env) retry(t *testing.T, r runs.Retry, want int, why string) {
	t.Helper()
	n, err := e.svc.Runs.RetryReviews(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	tickets, err := e.svc.Runs.RetryTickets(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	n += tickets
	if n != want {
		t.Fatalf("%s: started %d, want %d", why, n, want)
	}
}

// A failed Engineer run starts again an hour after it ended, at most Times in a row; a cancelled
// one doesn't.
func TestRetryEngineer(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	r := runs.Retry{After: time.Hour, Times: 2}
	wi, err := e.svc.Runs.CreateWorkItem(ctx, e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	first := wi.LatestRun.ID
	if _, _, err := e.svc.Runs.Start(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.Finish(ctx, first, "failed", "The model went away."); err != nil {
		t.Fatal(err)
	}
	e.retry(t, r, 0, "just failed")
	e.endedAgo(t, first)
	e.retry(t, r, 1, "an hour after the failure")
	e.retry(t, r, 0, "while the retry is queued")

	wi, _ = e.svc.Runs.WorkItem(ctx, wi.ID)
	if wi.LatestRun.ID == first || wi.LatestRun.Status != "queued" {
		t.Fatalf("latest run = %+v, want a new queued one", wi.LatestRun)
	}
	var by uuid.UUID
	if err := e.pool.QueryRow(ctx, "SELECT created_by FROM runs WHERE id = $1", wi.LatestRun.ID).Scan(&by); err != nil || by != e.user.ID {
		t.Errorf("the retry runs for the ticket's person: %v %v", by, err)
	}
	e.fail(t, wi.LatestRun.ID)
	e.retry(t, r, 1, "second failure")
	wi, _ = e.svc.Runs.WorkItem(ctx, wi.ID)
	e.fail(t, wi.LatestRun.ID)
	e.retry(t, r, 0, "three failures in a row, two retries allowed")

	// A person starts it again; they cancel it: no retry.
	run, err := e.svc.Runs.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.Cancel(ctx, e.user, run.ID); err != nil {
		t.Fatal(err)
	}
	e.endedAgo(t, run.ID)
	e.retry(t, r, 0, "cancelled by a person")
}

// A failed review is planned again an hour after its run ended, once.
func TestRetryReview(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	r := runs.Retry{After: time.Hour, Times: 3}
	rr := e.request(t)
	e.fail(t, rr.LatestRun.ID)
	e.retry(t, r, 1, "an hour after the failure")
	if len(e.queue.starts) != 1 || e.queue.starts[0].request != rr.ID || e.queue.starts[0].user != e.user.ID {
		t.Fatalf("review starts = %+v", e.queue.starts)
	}
	e.retry(t, r, 0, "while the retry is planned")
	e.startReviews(t)
	got, _ := e.svc.Runs.ReviewRequest(ctx, rr.ID)
	if got.LatestRun == nil || got.LatestRun.ID == rr.LatestRun.ID || got.LatestRun.Status != "queued" {
		t.Fatalf("latest run = %+v, want a new queued one", got.LatestRun)
	}
	if _, err := e.svc.Runs.Cancel(ctx, e.user, got.LatestRun.ID); err != nil {
		t.Fatal(err)
	}
	e.endedAgo(t, got.LatestRun.ID)
	e.retry(t, r, 0, "cancelled by a person")
}

// Summaries (and audits, the same query) stop retrying after Times failures at one commit;
// "Summarise now" still works.
func TestSummaryRetriesStop(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	if err := e.svc.Runs.RecordSync(ctx, e.repo.ID, strings.Repeat("a", 40), nil); err != nil {
		t.Fatal(err)
	}
	limits := runs.SummaryLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: time.Hour, Times: 1}}
	failPending := func() {
		t.Helper()
		st, err := e.svc.Runs.SummaryState(ctx, e.repo.ID)
		if err != nil || st.Pending == nil || st.Pending.RunID == nil {
			t.Fatalf("no pending summary: %+v %v", st, err)
		}
		run, err := e.svc.Runs.Finish(ctx, *st.Pending.RunID, "failed", "The model went away.")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Runs.FinishSummary(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(ctx, "UPDATE repo_summaries SET finished_at = now() - interval '2 hours' WHERE run_id = $1", run.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.svc.Runs.StartSummaries(ctx, limits); err != nil || n != 1 {
		t.Fatalf("first summary: %d %v", n, err)
	}
	failPending()
	if n, _ := e.svc.Runs.StartSummaries(ctx, limits); n != 1 {
		t.Fatalf("retry after the first failure: %d", n)
	}
	failPending()
	if n, _ := e.svc.Runs.StartSummaries(ctx, limits); n != 0 {
		t.Fatalf("retried after two failures at one commit, one retry allowed: %d", n)
	}
	if _, err := e.svc.Runs.SummarizeNow(ctx, e.user, e.repo.ID); err != nil {
		t.Fatalf("Summarise now after the retries: %v", err)
	}
}

// "Start again" on a run's page: the ticket's Engineer runs again at once; a review is planned
// again; a run that hasn't ended can't be started again.
func TestRetryRun(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	wi, err := e.svc.Runs.CreateWorkItem(ctx, e.user, runs.WorkItemInput{RepoID: e.repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Runs.RetryRun(ctx, e.user, wi.LatestRun.ID); err == nil {
		t.Error("a queued run can't be started again")
	}
	e.fail(t, wi.LatestRun.ID)
	res, err := e.svc.Runs.RetryRun(ctx, e.user, wi.LatestRun.ID)
	if err != nil || res.RunID == nil || *res.RunID == wi.LatestRun.ID {
		t.Fatalf("Engineer: %+v %v, want a new run", res, err)
	}

	rr := e.request(t)
	e.fail(t, rr.LatestRun.ID)
	res, err = e.svc.Runs.RetryRun(ctx, e.user, rr.LatestRun.ID)
	if err != nil || res.RunID != nil || res.Note == "" || len(e.queue.starts) != 1 {
		t.Fatalf("review: %+v %v, starts %+v: want it planned again", res, err, e.queue.starts)
	}
}
