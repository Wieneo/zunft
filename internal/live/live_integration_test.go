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
