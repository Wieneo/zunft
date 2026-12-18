package agents_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/indexer"
	"zunft/internal/runs"
)

// fail starts a run and ends it failed, as if it had ended hours ago.
func (e *env) fail(t *testing.T, id uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	if _, _, err := e.Runs.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(ctx, id, enum.RunFailed, "The model went away."); err != nil {
		t.Fatal(err)
	}
	e.endedAgo(t, id)
}

func (e *env) endedAgo(t *testing.T, id uuid.UUID) {
	t.Helper()
	if _, err := e.Pool.Exec(t.Context(), "UPDATE runs SET finished_at = now() - interval '2 hours' WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
}

func (e *env) retry(t *testing.T, r runs.Retry, want int, why string) {
	t.Helper()
	n, err := e.QA.RetryReviews(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	tickets, err := e.Engineer.RetryTickets(t.Context(), r)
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
	wi, err := e.Engineer.CreateWorkItem(ctx, e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	first := wi.LatestRun.ID
	if _, _, err := e.Runs.Start(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(ctx, first, enum.RunFailed, "The model went away."); err != nil {
		t.Fatal(err)
	}
	e.retry(t, r, 0, "just failed")
	e.endedAgo(t, first)
	e.retry(t, r, 1, "an hour after the failure")
	e.retry(t, r, 0, "while the retry is queued")

	wi, _ = e.Engineer.WorkItem(ctx, wi.ID)
	if wi.LatestRun.ID == first || wi.LatestRun.Status != enum.RunQueued {
		t.Fatalf("latest run = %+v, want a new queued one", wi.LatestRun)
	}
	var by uuid.UUID
	if err := e.Pool.QueryRow(ctx, "SELECT created_by FROM runs WHERE id = $1", wi.LatestRun.ID).Scan(&by); err != nil || by != e.User.ID {
		t.Errorf("the retry runs for the ticket's person: %v %v", by, err)
	}
	e.fail(t, wi.LatestRun.ID)
	e.retry(t, r, 1, "second failure")
	wi, _ = e.Engineer.WorkItem(ctx, wi.ID)
	e.fail(t, wi.LatestRun.ID)
	e.retry(t, r, 0, "three failures in a row, two retries allowed")

	// A person starts it again; they cancel it: no retry.
	run, err := e.Engineer.StartEngineer(ctx, e.User, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Cancel(ctx, e.User, run.ID); err != nil {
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
	rr := e.Request(t)
	e.fail(t, rr.LatestRun.ID)
	e.retry(t, r, 1, "an hour after the failure")
	if len(e.Queue.Starts) != 1 || e.Queue.Starts[0].Request != rr.ID || e.Queue.Starts[0].User != e.User.ID {
		t.Fatalf("review starts = %+v", e.Queue.Starts)
	}
	e.retry(t, r, 0, "while the retry is planned")
	e.StartReviews(t)
	got, _ := e.QA.ReviewRequest(ctx, rr.ID)
	if got.LatestRun == nil || got.LatestRun.ID == rr.LatestRun.ID || got.LatestRun.Status != enum.RunQueued {
		t.Fatalf("latest run = %+v, want a new queued one", got.LatestRun)
	}
	if _, err := e.Runs.Cancel(ctx, e.User, got.LatestRun.ID); err != nil {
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
	if err := e.Runs.RecordSync(ctx, e.Repo.ID, strings.Repeat("a", 40), nil); err != nil {
		t.Fatal(err)
	}
	limits := indexer.SummaryLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: time.Hour, Times: 1}}
	failPending := func() {
		t.Helper()
		st, err := e.Indexer.SummaryState(ctx, e.Repo.ID)
		if err != nil || st.Pending == nil || st.Pending.RunID == nil {
			t.Fatalf("no pending summary: %+v %v", st, err)
		}
		run, err := e.Runs.Finish(ctx, *st.Pending.RunID, enum.RunFailed, "The model went away.")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Indexer.FinishSummary(ctx, run); err != nil {
			t.Fatal(err)
		}
		if _, err := e.Pool.Exec(ctx, "UPDATE repo_summaries SET finished_at = now() - interval '2 hours' WHERE run_id = $1", run.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.Indexer.StartSummaries(ctx, limits); err != nil || n != 1 {
		t.Fatalf("first summary: %d %v", n, err)
	}
	failPending()
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 1 {
		t.Fatalf("retry after the first failure: %d", n)
	}
	failPending()
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Fatalf("retried after two failures at one commit, one retry allowed: %d", n)
	}
	if _, err := e.Indexer.SummarizeNow(ctx, e.User, e.Repo.ID); err != nil {
		t.Fatalf("Summarise now after the retries: %v", err)
	}
}

// "Start again" on a run's page: the ticket's Engineer runs again at once; a review is planned
// again; a run that hasn't ended can't be started again.
func TestRetryRun(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	wi, err := e.Engineer.CreateWorkItem(ctx, e.User, engineer.WorkItemInput{RepoID: e.Repo.ID, Title: "Add Median", Start: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.RetryRun(ctx, e.User, wi.LatestRun.ID); err == nil {
		t.Error("a queued run can't be started again")
	}
	e.fail(t, wi.LatestRun.ID)
	res, err := e.Runs.RetryRun(ctx, e.User, wi.LatestRun.ID)
	if err != nil || res.RunID == nil || *res.RunID == wi.LatestRun.ID {
		t.Fatalf("Engineer: %+v %v, want a new run", res, err)
	}

	rr := e.Request(t)
	e.fail(t, rr.LatestRun.ID)
	res, err = e.Runs.RetryRun(ctx, e.User, rr.LatestRun.ID)
	if err != nil || res.RunID != nil || res.Note == "" || len(e.Queue.Starts) != 1 {
		t.Fatalf("review: %+v %v, starts %+v: want it planned again", res, err, e.Queue.Starts)
	}
}
