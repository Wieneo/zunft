package sources_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
	"zunft/internal/secretbox"
	"zunft/internal/sources"
	"zunft/internal/testdb"
)

type queue struct {
	mu      sync.Mutex
	sources []uuid.UUID
	app     int
	repos   []uuid.UUID
}

func (q *queue) EnqueueSourceSync(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sources = append(q.sources, id)
	return nil
}

func (q *queue) EnqueueAppSync(_ context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.app++
	return nil
}

func (q *queue) EnqueueRepoSync(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.repos = append(q.repos, id)
	return nil
}

type ghRepo struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	CloneURL      string `json:"clone_url"`
	DefaultBranch string `json:"default_branch"`
	Archived      bool   `json:"archived"`
}

// fakeGitHub is GitHub Enterprise's API for one organisation, two repositories per page.
type fakeGitHub struct {
	mu    sync.Mutex
	repos []ghRepo
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer ghp_good" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
		return
	}
	if r.URL.Path != "/api/v3/orgs/example-org/repos" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
		return
	}
	f.mu.Lock()
	repos := slices.Clone(f.repos)
	f.mu.Unlock()
	page := 1
	if r.URL.Query().Get("page") == "2" {
		page = 2
	}
	from, to := (page-1)*2, min(page*2, len(repos))
	if from > len(repos) {
		from = len(repos)
	}
	if to < len(repos) {
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/api/v3/orgs/example-org/repos?page=2&per_page=100&type=all>; rel="next"`, r.Host))
	}
	_ = json.NewEncoder(w).Encode(repos[from:to])
}

type glProject struct {
	ID                int64  `json:"id"`
	PathWithNamespace string `json:"path_with_namespace"`
	HTTPURLToRepo     string `json:"http_url_to_repo"`
	DefaultBranch     string `json:"default_branch"`
	Archived          bool   `json:"archived"`
	EmptyRepo         bool   `json:"empty_repo"`
}

// fakeGitLab is a GitLab's API for one group with a subgroup, one project per page.
func fakeGitLab(projects []glProject) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Private-Token") != "glpat-good" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"401 Unauthorized"}`))
			return
		}
		if !strings.HasPrefix(r.URL.EscapedPath(), "/api/v4/groups/platform%2Fpayments/projects") || r.URL.Query().Get("include_subgroups") != "true" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"404 Group Not Found"}`))
			return
		}
		i := 0
		if p := r.URL.Query().Get("page"); p != "" && p != "1" {
			_, _ = fmt.Sscan(p, &i)
			i--
		}
		if i+1 < len(projects) {
			w.Header().Set("X-Next-Page", fmt.Sprint(i+2))
		}
		_ = json.NewEncoder(w).Encode(projects[i : i+1])
	}
}

func key() string {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return base64.StdEncoding.EncodeToString(k)
}

func repos(t *testing.T, q *dbq.Queries) map[string]dbq.Repo {
	t.Helper()
	all, err := q.ListRepos(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]dbq.Repo{}
	for _, r := range all {
		out[r.Name] = r
	}
	return out
}

func TestSources(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	q := dbq.New(pool)
	gh := &fakeGitHub{repos: []ghRepo{
		{ID: 1, FullName: "example-org/billing-api", CloneURL: "https://github.example.com/example-org/billing-api.git", DefaultBranch: "main"},
		{ID: 2, FullName: "example-org/ledger-api", CloneURL: "https://github.example.com/example-org/ledger-api.git", DefaultBranch: "master"},
		{ID: 3, FullName: "example-org/legacy-tool", CloneURL: "https://github.example.com/example-org/legacy-tool.git", DefaultBranch: "main"},
		{ID: 4, FullName: "example-org/old", CloneURL: "https://github.example.com/example-org/old.git", DefaultBranch: "main", Archived: true},
	}}
	ghSrv := httptest.NewServer(gh)
	defer ghSrv.Close()
	glSrv := httptest.NewServer(fakeGitLab([]glProject{
		{ID: 10, PathWithNamespace: "platform/payments/settlement", HTTPURLToRepo: "https://gitlab.example.com/platform/payments/settlement.git", DefaultBranch: "main"},
		{ID: 11, PathWithNamespace: "platform/payments/infra/charts", HTTPURLToRepo: "https://gitlab.example.com/platform/payments/infra/charts.git", DefaultBranch: "main"},
		{ID: 12, PathWithNamespace: "platform/payments/new", HTTPURLToRepo: "https://gitlab.example.com/platform/payments/new.git", EmptyRepo: true},
	}))
	defer glSrv.Close()

	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := sources.New(pool, sources.Config{
		Box: box, Queue: qu, AllowHTTP: true,
	}, slog.Default())

	// A wrong token is refused before anything is stored.
	_, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_wrong"})
	if err == nil || !strings.Contains(err.Error(), "refused the token") {
		t.Fatalf("wrong token: %v", err)
	}
	src, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_good", Excludes: []string{"example-org/legacy-*"}})
	if err != nil || src.TokenHint != "" || !src.HasToken {
		t.Fatalf("add: %+v, %v", src, err)
	}
	if len(qu.sources) != 1 {
		t.Errorf("adding a source must queue its listing: %v", qu.sources)
	}
	// The token is stored encrypted.
	var stored []byte
	_ = pool.QueryRow(ctx, "SELECT token FROM sources WHERE id = $1", src.ID).Scan(&stored)
	if len(stored) == 0 || bytes.Contains(stored, []byte("ghp_good")) {
		t.Error("the token must be stored encrypted")
	}

	// The first listing: two repositories (legacy-tool filtered out, old archived on the server).
	res, err := svc.Sync(ctx, src.ID)
	if err != nil || res != (sources.Result{Added: 2}) {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	got := repos(t, q)
	billing, ledger := got["example-org/billing-api"], got["example-org/ledger-api"]
	if billing.Remote != "https://github.example.com/example-org/billing-api.git" || ledger.DefaultBranch != "master" || len(got) != 2 {
		t.Fatalf("repos: %+v", got)
	}
	if len(qu.repos) != 2 {
		t.Errorf("new repositories must be fetched: %v", qu.repos)
	}
	if cred, err := svc.Credential(ctx, billing.ID); err != nil || cred.Token != "ghp_good" || cred.Username != "x-access-token" {
		t.Errorf("credential: %+v, %v", cred, err)
	}

	// On the server: billing-api renamed, ledger-api deleted. The same repository keeps its id.
	gh.mu.Lock()
	gh.repos[0].FullName, gh.repos[0].CloneURL = "example-org/billing-service", "https://github.example.com/example-org/billing-service.git"
	gh.repos = slices.Delete(gh.repos, 1, 2)
	gh.mu.Unlock()
	if res, err := svc.Sync(ctx, src.ID); err != nil || res != (sources.Result{Updated: 1, Archived: 1}) {
		t.Fatalf("second sync: %+v, %v", res, err)
	}
	got = repos(t, q)
	if got["example-org/billing-service"].ID != billing.ID || got["example-org/ledger-api"].ArchivedAt == nil ||
		!strings.Contains(got["example-org/ledger-api"].ArchivedReason, "no longer in example-org") {
		t.Fatalf("after the rename: %+v", got)
	}

	// A filter that leaves billing out archives it, with that reason.
	if _, err := svc.Update(ctx, lena, src.ID, nil, nil, []string{"example-org/billing-*", "example-org/legacy-*"}); err != nil {
		t.Fatal(err)
	}
	if res, _ := svc.Sync(ctx, src.ID); res.Archived != 1 {
		t.Errorf("filtered: %+v", res)
	}
	if r := repos(t, q)["example-org/billing-service"]; r.ArchivedAt == nil || !strings.Contains(r.ArchivedReason, "filters") {
		t.Errorf("filtered: %+v", r)
	}

	// GitLab: nested groups over two pages; empty projects wait until they have something.
	gl, err := svc.Add(ctx, lena, sources.Input{Kind: "gitlab", URL: glSrv.URL, Scope: "platform/payments", Token: "glpat-good"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := svc.Sync(ctx, gl.ID); err != nil || res.Added != 2 {
		t.Fatalf("gitlab sync: %+v, %v", res, err)
	}
	charts := repos(t, q)["platform/payments/infra/charts"]
	if cred, _ := svc.Credential(ctx, charts.ID); cred.Username != "oauth2" || cred.Token != "glpat-good" {
		t.Errorf("gitlab credential: %+v", cred)
	}
	// The same organisation twice is refused.
	if _, err := svc.Add(ctx, lena, sources.Input{Kind: "gitlab", URL: glSrv.URL, Scope: "platform/payments", Token: "glpat-good"}); err == nil {
		t.Error("a source can be added once")
	}

	// Removing a source archives its repositories; they lose their token and fetch as public.
	if err := svc.Remove(ctx, lena, gl.ID); err != nil {
		t.Fatal(err)
	}
	charts = repos(t, q)["platform/payments/infra/charts"]
	if charts.ArchivedAt == nil || charts.SourceID != nil {
		t.Errorf("after removing its source: %+v", charts)
	}
	if cred, _ := svc.Credential(ctx, charts.ID); cred.Token != "" {
		t.Errorf("sourceless credential must be empty: %+v", cred)
	}
	list, _ := svc.List(ctx)
	if len(list) != 1 || list[0].Repos != 0 || list[0].Archived != 2 {
		t.Errorf("sources: %+v", list)
	}

	// Without a secret key, a token can't be stored; a public source works.
	nokey, _ := secretbox.New("")
	plain := sources.New(pool, sources.Config{Box: nokey, Queue: qu, AllowHTTP: true}, slog.Default())
	if _, err := plain.Add(ctx, lena, sources.Input{Kind: "gitlab", URL: glSrv.URL, Scope: "other", Token: "glpat-good"}); err == nil || !strings.Contains(err.Error(), "ZUNFT_SECRET_KEY") {
		t.Errorf("without a key: %v", err)
	}
}

// TestSourceReaddedWithKeptNames: a repository whose name outlives its removed source keeps the
// name (archived). A source added again for the same organisation must not try to rename its
// repositories into those kept names and, failing, archive them all; the repositories keep their
// server-prefixed names instead (zunft on ci-dev once listed every repository as archived).
func TestSourceReaddedWithKeptNames(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	q := dbq.New(pool)

	// The name the source will report is already taken, by a repository whose source is gone.
	twin, err := q.InsertRepo(ctx, dbq.InsertRepoParams{Name: "example-org/billing-api", Remote: "https://github.example.com/example-org/billing-api.git", DefaultBranch: "main", CreatedBy: &lena.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.ArchiveRepo(ctx, dbq.ArchiveRepoParams{ID: twin.ID, ArchivedReason: "Its source was removed."}); err != nil {
		t.Fatal(err)
	}

	gh := &fakeGitHub{repos: []ghRepo{
		{ID: 1, FullName: "example-org/billing-api", CloneURL: "https://github.example.com/example-org/billing-api.git", DefaultBranch: "main"},
	}}
	ghSrv := httptest.NewServer(gh)
	defer ghSrv.Close()

	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := sources.New(pool, sources.Config{Box: box, Queue: qu, AllowHTTP: true}, slog.Default())
	src, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_good"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := svc.Sync(ctx, src.ID); err != nil || res != (sources.Result{Added: 1}) {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	u, _ := url.Parse(ghSrv.URL)
	prefixed := u.Hostname() + "/example-org/billing-api"
	got := repos(t, q)
	if r := got[prefixed]; r.ArchivedAt != nil {
		t.Fatalf("the new repository must not be archived on its first listing: %+v", r)
	}
	if r := got["example-org/billing-api"]; r.ArchivedAt == nil || r.ID != twin.ID {
		t.Fatalf("the twin must stay, archived: %+v", r)
	}

	// The next listing must not rename the repository into the taken name, fail and archive it.
	if res, err := svc.Sync(ctx, src.ID); err != nil || res != (sources.Result{}) {
		t.Fatalf("second sync: %+v, %v", res, err)
	}
	got = repos(t, q)
	if r := got[prefixed]; r.ArchivedAt != nil {
		t.Fatalf("a listed repository must survive a listing with taken names: %+v", r)
	}
	list, _ := svc.List(ctx)
	if len(list) != 1 || list[0].Repos != 1 || list[0].Archived != 0 {
		t.Errorf("sources: %+v", list)
	}
}

// TestGithubAppLists: the GitHub App lists a GitHub source's repositories (D128), so the source
// needs no token; Settings gets the App's installations, and List now enqueues their listing.
func TestGithubAppLists(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	q := dbq.New(pool)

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
	if _, err := gh.AddRepo("example-org", "ledger-api", map[string]string{"README.md": "hello\n"}); err != nil {
		t.Fatal(err)
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}

	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := sources.New(pool, sources.Config{
		Box: box, Queue: qu, AllowHTTP: true, AppID: app.AppID(), AppURL: gh.BaseURL, App: app,
	}, slog.Default())

	// No token: the App covers the organisation, so Add stores the source without listing it.
	src, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: gh.BaseURL, Scope: "example-org"})
	if err != nil {
		t.Fatal(err)
	}

	// The listing goes through the App.
	res, err := svc.Sync(ctx, src.ID)
	if err != nil || res != (sources.Result{Added: 2}) {
		t.Fatalf("sync through the App: %+v, %v", res, err)
	}
	for name := range repos(t, q) {
		if name != "example-org/payments-api" && name != "example-org/ledger-api" {
			t.Errorf("unexpected repository %q", name)
		}
	}

	// The App's installations are recorded for Settings, and List marks the source covered.
	if err := svc.SyncApp(ctx); err != nil {
		t.Fatal(err)
	}
	st := svc.AppStatus(ctx)
	if !st.Configured || len(st.Installations) != 1 || st.Installations[0].Org != "example-org" ||
		st.Installations[0].Repos != 2 || st.Installations[0].Selection != "all" {
		t.Fatalf("app status: %+v", st)
	}
	if got, _ := svc.Get(ctx, src.ID); !got.App {
		t.Error("List must mark the App-covered source")
	}

	// List now enqueues the App's listing.
	if err := svc.SyncAppNow(ctx); err != nil {
		t.Fatal(err)
	}
	if qu.app != 1 {
		t.Errorf("app sync must be queued: %d", qu.app)
	}
}

// TestAppNotInstalled: a GitHub source the App doesn't cover and that has no token syncs with a
// message that says so (D128), instead of a token-less public listing's 404.
func TestAppNotInstalled(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})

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
	gh.AddRepo("other-org", "private-api", map[string]string{"README.md": "hello\n"})
	gh.Uninstall("other-org", "private-api") // the App stays on example-org only
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}

	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := sources.New(pool, sources.Config{
		Box: box, Queue: qu, AllowHTTP: true, AppID: app.AppID(), AppURL: gh.BaseURL, App: app,
	}, slog.Default())

	src, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: gh.BaseURL, Scope: "other-org"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Sync(ctx, src.ID); err == nil || !strings.Contains(err.Error(), "isn't installed on other-org") {
		t.Fatalf("sync: %v, want the App-not-installed message", err)
	}
	got, _ := svc.Get(ctx, src.ID)
	if got.SyncError == "" || !strings.Contains(got.SyncError, "isn't installed") {
		t.Errorf("the source must carry the failure: %+v", got)
	}
}

// TestSourceRevivedWhenSourceReturns: a repository whose source was removed (its row archived,
// without a source) comes back in its own row when a source lists it again — under its own name,
// not as a twin under a host-prefixed name. The situation zunft-org/zunft was in once, after its
// token source went and a GitHub App source had it again.
func TestSourceRevivedWhenSourceReturns(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	q := dbq.New(pool)
	gh := &fakeGitHub{repos: []ghRepo{
		{ID: 1, FullName: "example-org/billing-api", CloneURL: "https://github.example.com/example-org/billing-api.git", DefaultBranch: "main"},
	}}
	ghSrv := httptest.NewServer(gh)
	defer ghSrv.Close()

	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := sources.New(pool, sources.Config{Box: box, Queue: qu, AllowHTTP: true}, slog.Default())
	src, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_good"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := svc.Sync(ctx, src.ID); err != nil || res != (sources.Result{Added: 1}) {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	first := repos(t, q)["example-org/billing-api"]

	// The source is removed: the row stays, archived, without a source, its history kept.
	if err := svc.Remove(ctx, lena, src.ID); err != nil {
		t.Fatal(err)
	}
	if r := repos(t, q)["example-org/billing-api"]; r.ArchivedAt == nil || r.SourceID != nil {
		t.Fatalf("after removal: %+v", r)
	}

	// The same organisation is a source again and lists the repository: it comes back in its own
	// row, under its own name.
	src2, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_good"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Sync(ctx, src2.ID)
	if err != nil || res != (sources.Result{Updated: 1}) {
		t.Fatalf("sync after the source returned: %+v, %v", res, err)
	}
	u, _ := url.Parse(ghSrv.URL)
	got := repos(t, q)
	back := got["example-org/billing-api"]
	if back.ID != first.ID || back.ArchivedAt != nil || back.SourceID == nil || *back.SourceID != src2.ID {
		t.Fatalf("the repository must come back in its own row: %+v", back)
	}
	if _, shadow := got[u.Hostname()+"/example-org/billing-api"]; shadow {
		t.Errorf("no host-prefixed twin may appear: %+v", got)
	}
	if len(qu.repos) != 2 || qu.repos[1] != back.ID {
		t.Errorf("the revived repository must be fetched: %v", qu.repos)
	}

	// And it stays put on the next listing.
	if res, err := svc.Sync(ctx, src2.ID); err != nil || res != (sources.Result{}) {
		t.Fatalf("second listing must be a no-op: %+v, %v", res, err)
	}
}

// TestSourceReturnHealsHostPrefixedTwin: a Zunft that couldn't bring a repository's original row
// back left it archived and added the repository under a host-prefixed name instead. When the
// original row can come back, that prefixed row retires (archived, detached) and the original
// takes its place under its own name.
func TestSourceReturnHealsHostPrefixedTwin(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	q := dbq.New(pool)
	gh := &fakeGitHub{repos: []ghRepo{
		{ID: 1, FullName: "example-org/billing-api", CloneURL: "https://github.example.com/example-org/billing-api.git", DefaultBranch: "main"},
	}}
	ghSrv := httptest.NewServer(gh)
	defer ghSrv.Close()

	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := sources.New(pool, sources.Config{Box: box, Queue: qu, AllowHTTP: true}, slog.Default())
	orig, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_good"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := svc.Sync(ctx, orig.ID); err != nil || res != (sources.Result{Added: 1}) {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	first := repos(t, q)["example-org/billing-api"]
	if err := svc.Remove(ctx, lena, orig.ID); err != nil {
		t.Fatal(err)
	}

	// The source returns; the old Zunft added the repository under the host-prefixed name
	// instead. Make that state: the prefixed row, active, beside the archived original.
	src, err := svc.Add(ctx, lena, sources.Input{Kind: "github", URL: ghSrv.URL, Scope: "example-org", Token: "ghp_good"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(ghSrv.URL)
	if _, err := q.InsertSourceRepo(ctx, dbq.InsertSourceRepoParams{
		Name: u.Hostname() + "/example-org/billing-api", Remote: "https://github.example.com/example-org/billing-api.git",
		DefaultBranch: "main", SourceID: &src.ID, ExternalID: "1",
	}); err != nil {
		t.Fatal(err)
	}

	// The listing sees the original row can come back: the prefixed row retires, the original
	// comes back under its own name.
	res, err := svc.Sync(ctx, src.ID)
	if err != nil || res != (sources.Result{Updated: 1, Archived: 1}) {
		t.Fatalf("sync: %+v, %v", res, err)
	}
	got := repos(t, q)
	back := got["example-org/billing-api"]
	if back.ID != first.ID || back.ArchivedAt != nil || back.SourceID == nil || *back.SourceID != src.ID {
		t.Fatalf("the original row must come back: %+v", back)
	}
	shadow := got[u.Hostname()+"/example-org/billing-api"]
	if shadow.ArchivedAt == nil || shadow.SourceID != nil || shadow.ExternalID != "" {
		t.Fatalf("the prefixed row must retire, detached: %+v", shadow)
	}
	if res, err := svc.Sync(ctx, src.ID); err != nil || res != (sources.Result{}) {
		t.Fatalf("the next listing must be a no-op: %+v, %v", res, err)
	}
}
