package indexer_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/agents/agentstest"
	"zunft/internal/enum"
	"zunft/internal/indexer"
	"zunft/internal/runs"
)

func TestSummaries(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	head := strings.Repeat("a", 40)
	if err := e.Runs.RecordSync(ctx, e.Repo.ID, head, nil); err != nil {
		t.Fatal(err)
	}
	limits := indexer.SummaryLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: 6 * time.Hour, Times: 3}}
	overview := func(want string, fields, current bool) {
		t.Helper()
		all, err := e.Indexer.SummaryOverview(ctx)
		b, ok := all[e.Repo.ID]
		if err != nil || !ok || b.State != want || (b.Fields != nil) != fields || b.Current != current {
			t.Errorf("overview: %+v (%v), want %s, fields %v, current %v", b, err, want, fields, current)
		}
	}
	// Without a summary, search finds the repository by name only.
	if hits, err := e.Indexer.SearchRepos(ctx, "demo", 5); err != nil || len(hits) != 1 || hits[0].Purpose != "" {
		t.Errorf("search by name: %+v, %v", hits, err)
	}
	if hits, _ := e.Indexer.SearchRepos(ctx, "percentiles", 5); len(hits) != 0 {
		t.Errorf("search before the summary: %+v", hits)
	}

	// The sweep starts an Indexer run for the repository; one at a time.
	if n, err := e.Indexer.StartSummaries(ctx, limits); err != nil || n != 1 {
		t.Fatalf("start: %d, %v", n, err)
	}
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("a second summary while one runs: %d", n)
	}
	st, _ := e.Indexer.SummaryState(ctx, e.Repo.ID)
	if st.Pending == nil || st.Pending.Status != "running" || st.Pending.Commit != head || st.Latest != nil {
		t.Fatalf("state: %+v", st)
	}
	overview("running", false, false)
	run, _, err := e.Runs.Start(ctx, *st.Pending.RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(ctx, run)
	if err != nil || b.Role != "indexer" || !b.ReadOnly || b.Base != head || b.Head != head ||
		!strings.Contains(b.Prompt, "at commit "+head) || !strings.Contains(b.Prompt, "submit_summary") {
		t.Fatalf("briefing: %+v, %v", b, err)
	}
	if _, base, h, err := e.Runs.Change(ctx, run); err != nil || base != head || h != head {
		t.Errorf("change: %s %s %v", base, h, err)
	}

	// An incomplete summary is refused with every problem at once.
	if _, err := e.Indexer.SubmitSummary(ctx, run, indexer.SummaryFields{Purpose: "short", Kind: "thing"}); err == nil ||
		!strings.Contains(err.Error(), "purpose") || !strings.Contains(err.Error(), "kind") {
		t.Errorf("bad summary: %v", err)
	}
	// Small models' slips: lists as strings.
	var raw indexer.RawSummaryInput
	if err := json.Unmarshal([]byte(`{
		"purpose": "Computes statistics for the reporting service: median, mean and percentiles over invoice amounts.",
		"kind": "library", "languages": "Go", "build": "go build ./...", "test": "go test ./...",
		"structure": "stats/: the functions\ncmd/stats: a command line tool",
		"uses": ["nothing beyond the standard library"], "conventions": "- table-driven tests\n- errors wrapped with %w"
	}`), &raw); err != nil {
		t.Fatal(err)
	}
	f, err := indexer.DecodeSummary(raw)
	if err != nil || len(f.Structure) != 2 || f.Structure[1].Path != "cmd/stats" || len(f.Conventions) != 2 || f.Languages[0] != "Go" {
		t.Fatalf("decode: %+v, %v", f, err)
	}
	sum, err := e.Indexer.SubmitSummary(ctx, run, f)
	if err != nil || sum.Status != "done" || !strings.Contains(sum.Text, "demo (library; Go): Computes statistics") ||
		!strings.Contains(sum.Text, "- cmd/stats: a command line tool") {
		t.Fatalf("submit: %+v, %v", sum, err)
	}
	if _, err := e.Indexer.SubmitSummary(ctx, run, f); !errors.Is(err, runs.ErrAlreadySubmitted) {
		t.Errorf("a second submit: %v", err)
	}
	if _, err := e.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	overview("done", true, true)

	// Other runs' briefings carry it; search finds it.
	qaRun, _, _ := e.Runs.Start(ctx, e.Request(t).LatestRun.ID)
	if b, _ := e.Runs.Briefing(ctx, qaRun); !strings.Contains(b.Prompt, "## About the repository") || !strings.Contains(b.Prompt, "median, mean and percentiles") {
		t.Errorf("QA briefing lacks the summary:\n%s", b.Prompt)
	} else if !strings.Contains(b.Prompt, "Your working directory is the repository's root") || !strings.Contains(b.Prompt, "demo is the repository's name") {
		t.Errorf("QA briefing doesn't say where the code is:\n%s", b.Prompt)
	}
	for _, q := range []string{"percentiles", "invoice statistics", "demo"} {
		if hits, err := e.Indexer.SearchRepos(ctx, q, 5); err != nil || len(hits) != 1 || hits[0].Repo != "demo" || hits[0].Kind != "library" {
			t.Errorf("search %q: %+v, %v", q, hits, err)
		}
	}
	if hits, _ := e.Indexer.SearchRepos(ctx, "kubernetes operator", 5); len(hits) != 0 {
		t.Errorf("unrelated search: %+v", hits)
	}

	// The branch moves: within the refresh interval nothing starts; after it, a new summary does.
	if err := e.Runs.RecordSync(ctx, e.Repo.ID, strings.Repeat("b", 40), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("within the refresh interval: %d", n)
	}
	overview("done", true, false)
	limits.Refresh = 0
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 1 {
		t.Fatalf("after the refresh interval: %d", n)
	}

	// That run fails: its summary fails, and isn't retried until Retry.After.
	st, _ = e.Indexer.SummaryState(ctx, e.Repo.ID)
	failed, err := e.Runs.Finish(ctx, *st.Pending.RunID, enum.RunFailed, "The agent ended without submitting its result.")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Indexer.FinishSummary(ctx, failed); err != nil {
		t.Fatal(err)
	}
	st, _ = e.Indexer.SummaryState(ctx, e.Repo.ID)
	if st.Pending == nil || st.Pending.Status != "failed" || st.Latest == nil || st.Latest.Commit != head {
		t.Fatalf("after the failure: %+v", st)
	}
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("retried too soon: %d", n)
	}
	overview("failed", true, false)
	limits.Retry.After = 0
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 1 {
		t.Errorf("retry: %d", n)
	}
	// On demand, while one runs: refused.
	if _, err := e.Indexer.SummarizeNow(ctx, e.User, e.Repo.ID); err == nil {
		t.Error("summarising while a summary runs must be refused")
	}
}

// "Summarise now" holds to the parallel limit: with every slot busy it queues first in line, and
// starts before the sweep's next pick when a slot is free.
func TestSummarizeNowQueues(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	limits := indexer.SummaryLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: 6 * time.Hour, Times: 3}}
	repos := []runs.Repo{e.Repo}
	for _, name := range []string{"second", "third"} {
		r, err := e.Runs.AddRepo(ctx, e.User, runs.RepoInput{Name: name, Remote: agentstest.GitRepo(t)})
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}
	for i, r := range repos {
		if err := e.Runs.RecordSync(ctx, r.ID, strings.Repeat(string(rune('a'+i)), 40), nil); err != nil {
			t.Fatal(err)
		}
	}
	// The sweep fills the one slot (Config.SummaryParallel is 0: one at a time) with demo.
	if n, err := e.Indexer.StartSummaries(ctx, limits); err != nil || n != 1 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	// third, by hand: queued, not started beside it.
	sum, err := e.Indexer.SummarizeNow(ctx, e.User, repos[2].ID)
	if err != nil || sum.Status != "queued" || sum.RunID != nil {
		t.Fatalf("summarise now with the slot busy: %+v, %v", sum, err)
	}
	if _, err := e.Indexer.SummarizeNow(ctx, e.User, repos[2].ID); err == nil || !strings.Contains(err.Error(), "queued") {
		t.Errorf("a second request while queued: %v", err)
	}
	st, err := e.Indexer.SummaryState(ctx, repos[2].ID)
	if err != nil || st.Pending == nil || st.Pending.Status != "queued" || st.Ahead != 0 {
		t.Errorf("queued state: %+v, %v", st, err)
	}
	if all, _ := e.Indexer.SummaryOverview(ctx); all[repos[2].ID].State != "queued" {
		t.Errorf("overview: %+v", all[repos[2].ID])
	}
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("a sweep while the slot is busy: %d", n)
	}
	// demo's run ends: third goes next, ahead of second, which the sweep would pick.
	st, _ = e.Indexer.SummaryState(ctx, repos[0].ID)
	done, err := e.Runs.Finish(ctx, *st.Pending.RunID, enum.RunFailed, "stopped")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Indexer.FinishSummary(ctx, done); err != nil {
		t.Fatal(err)
	}
	if n, err := e.Indexer.StartSummaries(ctx, limits); err != nil || n != 1 {
		t.Fatalf("sweep after the slot freed: %d, %v", n, err)
	}
	st, _ = e.Indexer.SummaryState(ctx, repos[2].ID)
	if st.Pending == nil || st.Pending.Status != "running" || st.Pending.RunID == nil || st.Pending.Commit != strings.Repeat("c", 40) {
		t.Fatalf("the queued summary must start first: %+v", st)
	}
	var by *uuid.UUID
	if err := e.Pool.QueryRow(ctx, "SELECT created_by FROM runs WHERE id = $1", *st.Pending.RunID).Scan(&by); err != nil || by == nil || *by != e.User.ID {
		t.Errorf("the run is the requester's: %v, %v", by, err)
	}
	if st, _ := e.Indexer.SummaryState(ctx, repos[1].ID); st.Pending != nil {
		t.Errorf("second must wait for the next slot: %+v", st.Pending)
	}
	// With a slot free, summarising now starts at once.
	st, _ = e.Indexer.SummaryState(ctx, repos[2].ID)
	done, _ = e.Runs.Finish(ctx, *st.Pending.RunID, enum.RunFailed, "stopped")
	_ = e.Indexer.FinishSummary(ctx, done)
	if sum, err := e.Indexer.SummarizeNow(ctx, e.User, repos[1].ID); err != nil || sum.Status != "running" || sum.RunID == nil {
		t.Errorf("summarise now with a free slot: %+v, %v", sum, err)
	}
}

// The Indexer's briefing lists the repositories and services it can name (D93). A summary with
// references it couldn't match is written again once the catalog gains a repository or a service,
// unless an engineer answered them; at most every Refresh.
func TestSummaryAgainForUnknownReferences(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	e.Indexer.WithKnown(func(_ context.Context, repo uuid.UUID) (string, error) {
		return "Repositories (1):\n- platform/fleet-tools — https://git.example.com/platform/fleet-tools.git", nil
	})
	if err := e.Runs.RecordSync(ctx, e.Repo.ID, strings.Repeat("a", 40), nil); err != nil {
		t.Fatal(err)
	}
	limits := indexer.SummaryLimits{Refresh: 24 * time.Hour, Retry: runs.Retry{After: time.Hour, Times: 3}}
	if n, err := e.Indexer.StartSummaries(ctx, limits); err != nil || n != 1 {
		t.Fatalf("start: %d, %v", n, err)
	}
	st, _ := e.Indexer.SummaryState(ctx, e.Repo.ID)
	run, _, err := e.Runs.Start(ctx, *st.Pending.RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(ctx, run)
	if err != nil || !strings.Contains(b.Prompt, "## The team's repositories and services\n\nRepositories (1):\n- platform/fleet-tools") ||
		!strings.Contains(b.Prompt, "`connections`") {
		t.Fatalf("briefing:\n%s\n%v", b.Prompt, err)
	}
	sum, err := e.Indexer.SubmitSummary(ctx, run, indexer.SummaryFields{
		Purpose: "Deploys the team's services to the clusters with Flux.", Kind: "infrastructure",
		Connections: []indexer.SummaryConnection{{To: "platform/fleet-tools", Kind: "library", Path: "clusters/prod.yaml:3", Quote: "git.example.com/platform/fleet-tools"}},
		Unmatched:   []indexer.SummaryReference{{Reference: "git.example.com/payments/deploy", Kind: "deploys", Path: "clusters/prod.yaml", Line: 9}},
	})
	if err != nil || len(sum.Fields.Connections) != 1 || sum.Fields.Connections[0].Path != "clusters/prod.yaml" || sum.Fields.Connections[0].Line != 3 {
		t.Fatalf("submit: %+v, %v", sum.Fields, err)
	}
	if _, err := e.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	// What the recorder stores once it found the line.
	if _, err := e.Pool.Exec(ctx, `INSERT INTO repo_connections (repo_id, summary_id, commit_sha, kind, reference, path, line)
		VALUES ($1, $2, $3, 'deploys', 'git.example.com/payments/deploy', 'clusters/prod.yaml', 9)`, e.Repo.ID, sum.ID, sum.Commit); err != nil {
		t.Fatal(err)
	}
	limits.Refresh = 0
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("nothing new in the catalog, yet summarised again: %d", n)
	}
	other, err := e.Runs.AddRepo(ctx, e.User, runs.RepoInput{Name: "payments-deploy", Remote: agentstest.GitRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	// Answered by an engineer: nothing to read again.
	if _, err := e.Pool.Exec(ctx, `INSERT INTO repo_links (from_repo, to_repo, kind, status, uses) VALUES ($1, $2, 'deploys', 'active', 'git.example.com/payments/deploy')`, e.Repo.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("answered, yet summarised again: %d", n)
	}
	if _, err := e.Pool.Exec(ctx, `DELETE FROM repo_links`); err != nil {
		t.Fatal(err)
	}
	limits.Refresh = 24 * time.Hour
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 0 {
		t.Errorf("within the refresh interval: %d", n)
	}
	limits.Refresh = 0
	if n, _ := e.Indexer.StartSummaries(ctx, limits); n != 1 {
		t.Fatalf("a new repository, so the Indexer reads it again: %d", n)
	}
	if st, _ := e.Indexer.SummaryState(ctx, e.Repo.ID); st.Pending == nil || st.Pending.Status != "running" {
		t.Errorf("state: %+v", st)
	}
}

func TestSummaryConnectionsChecked(t *testing.T) {
	for _, tc := range []struct {
		json, problem string
	}{
		{`{"connections": [{"to": "payments/ledger", "kind": "calls", "path": "a.yaml", "line": "14-16", "quote": "ledger.payments.svc"}]}`, ""},
		{`{"connections": [{"to": "payments/ledger", "kind": "uses", "path": "a.yaml", "line": 2, "quote": "ledger.payments.svc"}]}`, "each connection needs"},
		{`{"connections": [{"to": "payments/ledger", "kind": "calls", "path": "a.yaml", "quote": "ledger.payments.svc"}]}`, "each connection needs"},
		{`{"connections": [{"to": "payments/ledger", "kind": "calls", "path": "a.yaml", "line": 2}]}`, "needs quote"},
		{`{"connections": [{"to": "payments/ledger", "kind": "calls", "path": "a.yaml", "line": 2, "quote": "---"}]}`, "needs quote"},
		{`{"unmatched": [{"reference": "oci://ghcr.io/x/chart", "kind": "deploys", "path": "b.yaml:4", "external": true}]}`, ""},
		{`{"unmatched": [{"kind": "deploys", "path": "b.yaml", "line": 4}]}`, "each unmatched reference needs"},
	} {
		var raw indexer.RawSummaryInput
		if err := json.Unmarshal([]byte(tc.json), &raw); err != nil {
			t.Fatalf("%s: %v", tc.json, err)
		}
		f, _ := indexer.DecodeSummary(raw)
		f.Purpose, f.Kind = "Deploys the team's services to the clusters.", "infrastructure"
		err := f.Check()
		if tc.problem == "" && err != nil || tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)) {
			t.Errorf("%s: %v", tc.json, err)
		}
		if tc.problem == "" && len(f.Connections) == 1 && f.Connections[0].Line != 14 {
			t.Errorf("line range: %+v", f.Connections[0])
		}
		if tc.problem == "" && len(f.Unmatched) == 1 && (f.Unmatched[0].Path != "b.yaml" || f.Unmatched[0].Line != 4 || !f.Unmatched[0].External) {
			t.Errorf("path with line: %+v", f.Unmatched[0])
		}
	}
}
