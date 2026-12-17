package worker_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/secretbox"
	"zunft/internal/sources"
	"zunft/internal/testdb"
	"zunft/internal/worker"
)

// srcNoQueue records nothing: the tests here don't trigger a source listing that enqueues fetches.
type srcNoQueue struct{}

func (srcNoQueue) EnqueueSourceSync(context.Context, uuid.UUID) error { return nil }
func (srcNoQueue) EnqueueAppSync(context.Context) error               { return nil }
func (srcNoQueue) EnqueueRepoSync(context.Context, uuid.UUID) error   { return nil }

// TestAppSyncRunsAtListing: the worker's regular source listing also records the GitHub App's
// installations (D128), so Settings' App card fills in on its own.
func TestAppSyncRunsAtListing(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	ctx, cancel := context.WithCancel(t.Context())

	gh, err := githubtest.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	gh.BaseURL = srv.URL + "/gh"
	srv.Config.Handler = http.StripPrefix("/gh", gh)
	if _, err := gh.AddRepo("example-org", "payments-api", map[string]string{"README.md": "hello\n"}); err != nil {
		t.Fatal(err)
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, _ := secretbox.New(base64.StdEncoding.EncodeToString(key))
	srcSvc := sources.New(pool, sources.Config{
		Box: box, Queue: srcNoQueue{}, AllowHTTP: true, AppID: app.AppID(), AppURL: gh.BaseURL, App: app,
	}, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())

	done := make(chan error, 1)
	go func() {
		done <- worker.Run(ctx, pool, worker.Deps{Core: c, Memory: mem, Sources: srcSvc, Version: "test", Log: slog.Default()})
	}()

	// The source listing (a periodic job, on start) writes the App's installations.
	q := dbq.New(pool)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if st, err := q.GetAppStatus(t.Context()); err == nil && st.SyncedAt != nil &&
			strings.Contains(string(st.Installations), "example-org") {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("the worker never listed the App's installations")
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
