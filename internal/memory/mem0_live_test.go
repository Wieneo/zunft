package memory_test

import (
	"os"
	"testing"

	"zunft/internal/memory"
)

// TestMem0Live runs against a real Mem0 service, e.g. the one `make dev-services` starts:
//
//	ZUNFT_TEST_MEM0_URL=http://localhost:8072 ZUNFT_TEST_MEM0_TOKEN=zunft-dev-mem0-token go test ./internal/memory -run Mem0Live
//
// It stores verbatim text only, so it needs the embedding model but no extraction, and logs
// every hit's score. The scores calibrate the relevance gate (D132): ZUNFT_MEMORY_MIN_SCORE
// (default 0.4) must sit below every with-match query and above the unrelated ones, and
// MEM0_SEARCH_THRESHOLD (default 0.1 on Mem0's side) only trims what Mem0 already ranks
// below it. When the distribution moves (a new embedding model, new kinds of facts), adjust
// the defaults in internal/config/config.go and mem0/app.py and rerun this test.
func TestMem0Live(t *testing.T) {
	url, token := os.Getenv("ZUNFT_TEST_MEM0_URL"), os.Getenv("ZUNFT_TEST_MEM0_TOKEN")
	if url == "" {
		t.Skip("set ZUNFT_TEST_MEM0_URL and ZUNFT_TEST_MEM0_TOKEN to run against a Mem0 service")
	}
	e := memory.NewMem0Engine(url, token)
	ctx := t.Context()
	if err := e.Healthy(ctx); err != nil {
		t.Fatal(err)
	}
	facts := []struct {
		text    string
		queries []string
	}{
		{"The zunft-live-test service rotates its signing keys every 30 days", []string{
			"how often are signing keys rotated in zunft-live-test",
			"signing key rotation interval of the zunft-live-test service",
		}},
		{"The zunft-live-test on-call rotation changes on Mondays at 9:00 Europe/Berlin", []string{
			"when does the zunft-live-test on-call rotation change",
			"zunft-live-test on-call handover time",
		}},
		{"The zunft-live-test team reads Jira tickets with the get_jira_issue tool; pull requests are reviewed before they merge", []string{
			"how does the zunft-live-test team read jira tickets",
			"get_jira_issue and review pull requests in zunft-live-test",
		}},
	}
	var ids []string
	for i, f := range facts {
		got, err := e.Add(ctx, f.text, memory.AddOptions{Group: "test:live", Verbatim: true})
		if err != nil || len(got) != 1 {
			t.Fatalf("add %d = %+v, %v", i, got, err)
		}
		ids = append(ids, got[0].EngineID)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_ = e.Delete(ctx, id)
		}
	})

	// With-match queries: the fact comes back first and scores at or above the gate, so the
	// default ZUNFT_MEMORY_MIN_SCORE wouldn't drop a relevant hit. Below it, lower the default.
	for i, f := range facts {
		hits, err := e.Search(ctx, f.queries[0], 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 || hits[0].EngineID != ids[i] {
			t.Errorf("query %q should find its fact first, got %d hits starting %+v", f.queries[0], len(hits), firstHits(hits))
			continue
		}
		t.Logf("with-match %q: best score %.3f", f.queries[0], hits[0].Score)
		if hits[0].Score < memory.DefaultMinScore {
			t.Errorf("a relevant hit scores %.3f, under the default ZUNFT_MEMORY_MIN_SCORE %.2f: lower the default", hits[0].Score, memory.DefaultMinScore)
		}
		for i, h := range hits {
			t.Logf("  rank %d: id %s score %.3f", i+1, h.EngineID, h.Score)
		}
		for _, q := range f.queries[1:] {
			hits, err := e.Search(ctx, q, 5)
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) == 0 || hits[0].EngineID != ids[i] {
				t.Errorf("query %q should rank its fact first, got %d hits starting %+v", q, len(hits), firstHits(hits))
			}
		}
	}

	// Without-match queries: everything scores below the gate, so a query that matches
	// nothing gets no unrelated suggestion. At or above it, raise the default.
	for _, q := range []string{"purple elephant submarine", "how to bake a sourdough loaf for our offsite"} {
		hits, err := e.Search(ctx, q, 5)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hits {
			t.Logf("without-match %q: id %s score %.3f", q, h.EngineID, h.Score)
		}
		if len(hits) > 0 && hits[0].Score >= memory.DefaultMinScore {
			t.Errorf("an unrelated query scores %.3f, at or above the default ZUNFT_MEMORY_MIN_SCORE %.2f: raise the default", hits[0].Score, memory.DefaultMinScore)
		}
	}

	// Update and delete still work end to end on one of the facts.
	id := ids[0]
	if err := e.Update(ctx, id, "The zunft-live-test service rotates its signing keys every 90 days"); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(ctx, id); err != nil {
		t.Errorf("deleting twice must not fail: %v", err)
	}
}

func firstHits(hits []memory.Hit) []memory.Hit {
	if len(hits) > 2 {
		return hits[:2]
	}
	return hits
}
