package goproxy_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/goproxy"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

type noQueue struct{}

func (noQueue) EnqueueRun(context.Context, pgx.Tx, uuid.UUID) error { return nil }

func (noQueue) EnqueueChangeSetCheck(context.Context, pgx.Tx, uuid.UUID) error { return nil }

func (noQueue) EnqueueReviewStart(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestModuleProxy(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	svc := runs.New(pool, runs.Config{TokenBudget: 1000, QATimeout: time.Hour, AllowLocalRepos: true}, noQueue{}, slog.Default())
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	repo, _ := svc.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	rr, _ := svc.CreateReviewRequest(t.Context(), lena, runs.ReviewRequestInput{RepoID: repo.ID, Title: "x", Base: "main", Head: "main"})
	_ = svc.StartReview(t.Context(), rr.ID, lena.ID, time.Time{}, nil)
	rr, _ = svc.ReviewRequest(t.Context(), rr.ID)
	run, token, err := svc.Start(t.Context(), rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	// What the repository's go.sum lists, one of our own modules included.
	if err := svc.SetGoModules(t.Context(), run.ID, []string{"example.net/lib@v1.2.3", "github.com/example-org/shared@v1.0.0"}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var upstreamSaw, storageSaw []string
	// proxy.golang.org sends some zips from Google's storage, which runs can't reach.
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		storageSaw = append(storageSaw, r.URL.String()+" ua="+r.Header.Get("User-Agent"))
		mu.Unlock()
		_, _ = io.WriteString(w, "zip from storage")
	}))
	defer storage.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstreamSaw = append(upstreamSaw, r.URL.Path+" auth="+r.Header.Get("Authorization"))
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/klauspost/compress/@v/v1.19.2.zip") {
			http.Redirect(w, r, storage.URL+"/proxy-golang-org-prod/compress-v1.19.2.zip?Signature=abc", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	p, err := goproxy.New(svc, goproxy.Config{
		Upstream: upstream.URL, SumDB: upstream.URL + "/sumdb-upstream",
		Hosts: []string{"github.com", "golang.org"}, Private: "github.com/example-org/*",
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	defer srv.Close()

	get := func(tok, path string) int {
		res, err := http.Get(srv.URL + "/goproxy/" + tok + "/" + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, c := range []struct {
		path string
		want int
	}{
		{"example.net/lib/@v/v1.2.3.info", 200},                // in go.sum
		{"example.net/lib/@v/v1.2.3.zip", 200},                 // in go.sum
		{"example.net/lib/@v/v1.2.4.zip", 403},                 // another version, unknown host
		{"example.net/lib/@v/list", 403},                       // listing versions of an unknown host
		{"github.com/google/uuid/@v/list", 200},                // well-known host
		{"github.com/google/uuid/@latest", 200},                // well-known host
		{"github.com/!burnt!sushi/toml/@v/v1.4.0.mod", 200},    // escaped path
		{"github.com/klauspost/compress/@v/v1.19.2.zip", 200},  // redirected to storage
		{"github.com/example-org/shared/@v/v1.0.0.info", 403},  // ours, even though in go.sum
		{"github.com/example-org/billing/@v/v1.0.0.info", 403}, // ours
		{"attacker.example/c2VjcmV0/@v/v1.0.0.info", 403},      // made up
		{"sumdb/sum.golang.org/supported", 200},                // checksum database
		{"sumdb/sum.golang.org/tile/8/0/x001/234", 200},        // no module names in tiles
		{"sumdb/sum.golang.org/lookup/example.net/lib@v1.2.3", 200},
		{"sumdb/sum.golang.org/lookup/attacker.example/c2VjcmV0@v1.0.0", 403},
		{"sumdb/sum.golang.org/lookup/github.com/example-org/billing@v1.0.0", 403},
	} {
		if got := get(token, c.path); got != c.want {
			t.Errorf("%s: %d, want %d", c.path, got, c.want)
		}
	}
	if got := get("zrt_wrong", "github.com/google/uuid/@v/list"); got != 401 {
		t.Errorf("wrong token: %d, want 401", got)
	}
	// The proxy follows the redirect itself: the run gets the zip, not the address, which it
	// couldn't reach.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Get(srv.URL + "/goproxy/" + token + "/github.com/klauspost/compress/@v/v1.19.2.zip")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "zip from storage" || res.Header.Get("Location") != "" {
		t.Errorf("redirected zip: %d %q, Location %q", res.StatusCode, body, res.Header.Get("Location"))
	}

	mu.Lock()
	defer mu.Unlock()
	for _, s := range upstreamSaw {
		if strings.Contains(s, "example-org") || strings.Contains(s, "attacker") || strings.Contains(s, token) || !strings.HasSuffix(s, "auth=") {
			t.Errorf("upstream must never see our modules, made-up ones, the token or credentials: %s", s)
		}
	}
	// The 9 allowed and the zip again, but "supported", which the proxy answers itself; the
	// checksum database's requests go to its own upstream.
	if len(upstreamSaw) != 9 || !strings.Contains(strings.Join(upstreamSaw, " "), "/sumdb-upstream/lookup/example.net/lib@v1.2.3") {
		t.Errorf("upstream saw %d requests, want 9: %v", len(upstreamSaw), upstreamSaw)
	}
	for _, s := range storageSaw {
		if s != "/proxy-golang-org-prod/compress-v1.19.2.zip?Signature=abc ua=zunft-goproxy" {
			t.Errorf("storage must see only the address upstream gave and our User-Agent: %s", s)
		}
	}
	if len(storageSaw) != 2 {
		t.Errorf("storage saw %d requests, want 2", len(storageSaw))
	}

	// A refusal is in the run's transcript.
	events, _ := svc.Events(t.Context(), run.ID, 0, 100)
	refused := 0
	for _, e := range events {
		if e.Kind == "note" && strings.Contains(string(e.Data), "Module proxy refused") {
			refused++
		}
	}
	if refused != 7 {
		t.Errorf("refusals noted: %d, want 7", refused)
	}
}

func TestGoSum(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.sum", "github.com/google/uuid v1.6.0 h1:abc=\ngithub.com/google/uuid v1.6.0/go.mod h1:def=\n")
	write("tools/go.sum", "golang.org/x/mod v0.43.0/go.mod h1:ghi=\n")
	write("vendor/x/go.sum", "ignored.example/x v1.0.0 h1:zzz=\n")
	git(t, dir, "add", "-A")
	git(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "-m", "deps")

	got, err := goproxy.GoSum(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"github.com/google/uuid@v1.6.0", "golang.org/x/mod@v0.43.0"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("GoSum = %v, want %v", got, want)
	}
}
