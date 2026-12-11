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
// It stores verbatim text only, so it needs the embedding model but no extraction.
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
	facts, err := e.Add(ctx, "The zunft-live-test service rotates its signing keys every 30 days", memory.AddOptions{Group: "test:live", Verbatim: true})
	if err != nil || len(facts) != 1 {
		t.Fatalf("add = %+v, %v", facts, err)
	}
	id := facts[0].EngineID
	t.Cleanup(func() { _ = e.Delete(ctx, id) })

	hits, err := e.Search(ctx, "how often are signing keys rotated in zunft-live-test", 5)
	if err != nil || len(hits) == 0 || hits[0].EngineID != id {
		t.Fatalf("search should find the fact first, got %+v, %v", hits, err)
	}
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
