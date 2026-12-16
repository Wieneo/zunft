package live_test

import (
	"bufio"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/live"
	"zunft/internal/testdb"
)

// A change to a table people look at reaches every open event stream, gathered into one event.
func TestChangesReachTheBrowser(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	hub := live.New(pool.Config().ConnString(), slog.Default())
	hub.Gather = 200 * time.Millisecond
	hctx, stop := context.WithCancel(ctx)
	defer stop()
	go hub.Run(hctx)

	signedIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.ServeHTTP(w, r.WithContext(core.WithUser(r.Context(), lena)))
	}))
	defer signedIn.Close()
	anonymous := httptest.NewServer(hub)
	defer anonymous.Close()
	if res, err := http.Get(anonymous.URL); err != nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session: %v, %v", res, err)
	}

	res, err := http.Get(signedIn.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("headers: %v", res.Header)
	}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	// Wait for the stream to start, and for the hub to listen.
	waitLine(t, lines, ": connected")
	time.Sleep(300 * time.Millisecond)

	// Two tables in one burst: one event naming both. A table nobody looks at isn't announced.
	if _, err := pool.Exec(ctx, `INSERT INTO blocklist_terms (term) VALUES ('Project Falcon')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET display_name = 'Lena H.'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO repos (name, remote, default_branch) VALUES ('demo', 'https://example.com/demo.git', 'main')`); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	data := waitLine(t, lines, "data: ")
	if !strings.Contains(data, `"blocklist_terms"`) || !strings.Contains(data, `"repos"`) || strings.Contains(data, `"users"`) {
		t.Errorf("event: %s", data)
	}

	// A run is announced when its status changes, not with each model call's tokens.
	var runID string
	if err := pool.QueryRow(ctx, `INSERT INTO runs (role, status, repo_id, token_budget, backend, harness, deadline)
		SELECT 'qa', 'running', id, 1000, 'process', 'opencode', now() + interval '1 hour' FROM repos RETURNING id`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); !strings.Contains(data, `"runs"`) {
		t.Errorf("a new run: %s", data)
	}
	if _, err := pool.Exec(ctx, `UPDATE runs SET tokens_used = tokens_used + 10, deadline = deadline + interval '1 minute' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO blocklist_terms (term) VALUES ('Project Heron')`); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); strings.Contains(data, `"runs"`) || !strings.Contains(data, `"blocklist_terms"`) {
		t.Errorf("a model call's tokens were announced: %s", data)
	}
	if _, err := pool.Exec(ctx, `UPDATE runs SET status = 'succeeded', finished_at = now() WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); !strings.Contains(data, `"runs"`) {
		t.Errorf("a run that ended: %s", data)
	}

	// The gate's slots are announced when one is created, granted or freed (00059): the work
	// band's "model slots" stays current. The liveness touch (seen_at) announces nothing.
	var slotID int64
	if err := pool.QueryRow(ctx, `INSERT INTO llm_slots (priority, owner) VALUES (0, 'test') RETURNING id`).Scan(&slotID); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); !strings.Contains(data, `"llm_slots"`) {
		t.Errorf("a slot that waits: %s", data)
	}
	if _, err := pool.Exec(ctx, `UPDATE llm_slots SET granted_at = now() WHERE id = $1`, slotID); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); !strings.Contains(data, `"llm_slots"`) {
		t.Errorf("a slot that was granted: %s", data)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM llm_slots WHERE id = $1`, slotID); err != nil {
		t.Fatal(err)
	}
	waitLine(t, lines, "event: change")
	if data := waitLine(t, lines, "data: "); !strings.Contains(data, `"llm_slots"`) {
		t.Errorf("a slot that was freed: %s", data)
	}

	// The server shuts down: the stream ends.
	hub.Close()
	for range lines {
	}
}

func waitLine(t *testing.T, lines <-chan string, prefix string) string {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("the stream ended before %q", prefix)
			}
			if strings.HasPrefix(l, prefix) {
				return l
			}
		case <-deadline:
			t.Fatalf("no %q within 10 s", prefix)
		}
	}
}
