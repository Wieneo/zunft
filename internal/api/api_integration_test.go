package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/api"
	"zunft/internal/auth"
	"zunft/internal/cases"
	"zunft/internal/config"
	"zunft/internal/core"
	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/outbox"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/secretbox"
	"zunft/internal/sources"
	"zunft/internal/testdb"
)

// server is the API as cmd/zunft serves it: sessions, the user loaded from the session, and the
// services on a real database. Logging in goes through a route of the test's own.
type server struct {
	*httptest.Server
	client *http.Client
	user   core.User
	agents agents.Set
}

func newServer(t *testing.T) *server {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	if err != nil {
		t.Fatal(err)
	}
	insecure := false
	sm := auth.NewSessionManager(pool, config.Config{SessionTTL: time.Hour, SessionIdle: time.Hour, CookieSecure: &insecure})
	runSvc := agents.New(pool, agents.Config{Runs: runs.Config{Backend: "process", Harness: "opencode", TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, runstest.NoQueue{}, slog.Default())
	ob := outbox.New(pool, runSvc, runstest.NoQueue{}, nil, slog.Default())
	store := findings.New(pool)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secretbox.New(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	srcSvc := sources.New(pool, sources.Config{
		Box: box, Queue: apiQueue{}, AllowHTTP: true, AppID: 1, AppURL: "https://github.com",
	}, slog.Default())
	r := chi.NewRouter()
	r.Use(sm.LoadAndSave, auth.Middleware(sm, c, slog.Default()))
	r.Post("/test/login", func(_ http.ResponseWriter, r *http.Request) { _ = auth.Login(r.Context(), sm, u.ID) })
	api.Register(humachi.New(r, api.Config("test")), api.Services{
		Core: c, Memory: memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default()), Set: runSvc, Outbox: ob, Findings: store,
		Cases: cases.New(pool, runSvc, ob, store, slog.Default()), Sources: srcSvc, Sessions: sm, Version: "test",
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &server{Server: srv, client: &http.Client{Jar: jar}, user: u, agents: runSvc}
}

// call makes a request with the session's cookie and decodes a JSON answer into out, if given.
func (s *server) call(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	var payload bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&payload).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, _ := http.NewRequest(method, s.URL+path, &payload)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: %d, and the answer isn't JSON: %v", method, path, res.StatusCode, err)
		}
	}
	return res.StatusCode
}

// problem is the error body the UI reads.
type problem struct {
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

// A session is what opens the API: without one every answer is a 401 the UI can show, with one
// the person's own work goes through, and logging out closes it again.
func TestSession(t *testing.T) {
	s := newServer(t)
	var p problem
	if code := s.call(t, http.MethodGet, "/api/me", nil, &p); code != http.StatusUnauthorized || p.Detail != "Please log in." {
		t.Fatalf("without a session: %d %+v", code, p)
	}
	// Refused before the body is read: a wrong body doesn't tell an outsider what's valid.
	if code := s.call(t, http.MethodPost, "/api/repos", map[string]any{"nonsense": true}, &p); code != http.StatusUnauthorized {
		t.Errorf("a write without a session: %d", code)
	}
	s.call(t, http.MethodPost, "/test/login", nil, nil)
	var me core.User
	if code := s.call(t, http.MethodGet, "/api/me", nil, &me); code != http.StatusOK || me.ID != s.user.ID || me.DisplayName != "Lena Hoffmann" {
		t.Fatalf("with a session: %d %+v", code, me)
	}
	if code := s.call(t, http.MethodPost, "/api/auth/logout", nil, nil); code != http.StatusNoContent {
		t.Errorf("logout: %d", code)
	}
	if code := s.call(t, http.MethodGet, "/api/me", nil, &p); code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", code)
	}
	// Logging out without a session is fine too.
	if code := s.call(t, http.MethodPost, "/api/auth/logout", nil, nil); code != http.StatusNoContent {
		t.Errorf("logout without a session: %d", code)
	}
}

// From a request to the database and back: a repository, a change someone asks for and its case,
// with the errors a person can do something about as 404 and 422, each with its message.
func TestRepositoryTicketAndCase(t *testing.T) {
	s := newServer(t)
	s.call(t, http.MethodPost, "/test/login", nil, nil)
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	var p problem
	if code := s.call(t, http.MethodPost, "/api/repos", map[string]any{"name": "not a name!", "remote": dir}, &p); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "Name must look like") {
		t.Errorf("a bad name: %d %+v", code, p)
	}
	var repo runs.Repo
	if code := s.call(t, http.MethodPost, "/api/repos", map[string]any{"name": "billing-api", "remote": dir}, &repo); code != http.StatusOK || repo.Name != "billing-api" || repo.DefaultBranch != "main" {
		t.Fatalf("add a repository: %d %+v", code, repo)
	}
	if code := s.call(t, http.MethodPost, "/api/repos", map[string]any{"name": "billing-api", "remote": dir}, &p); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "exists") {
		t.Errorf("the same name again: %d %+v", code, p)
	}

	// Asking for a change opens a case, and the Architect plans it first (D112).
	var opened cases.Opened
	if code := s.call(t, http.MethodPost, "/api/cases", map[string]any{"repoId": repo.ID, "title": "Verify webhook signatures"}, &opened); code != http.StatusOK ||
		opened.CaseID == uuid.Nil || opened.DesignID == nil || opened.WorkItemID != nil {
		t.Fatalf("ask for a change: %d %+v", code, opened)
	}
	if code := s.call(t, http.MethodPost, "/api/cases", map[string]any{"repoId": repo.ID, "title": strings.Repeat("x", 201)}, &p); code != http.StatusUnprocessableEntity {
		t.Errorf("a title too long: %d %+v", code, p)
	}
	var list []cases.Case
	if code := s.call(t, http.MethodGet, "/api/cases", nil, &list); code != http.StatusOK || len(list) != 1 || list[0].ID != opened.CaseID ||
		list[0].Kind != enum.CaseKindTask || list[0].CreatedBy != "Lena Hoffmann" || list[0].Design == nil || list[0].Design.ID != *opened.DesignID || len(list[0].Tickets) != 0 {
		t.Fatalf("the change's case: %d %+v", code, list)
	}
	var one cases.CaseDetail
	if code := s.call(t, http.MethodGet, "/api/cases/"+opened.CaseID.String(), nil, &one); code != http.StatusOK || one.ID != opened.CaseID {
		t.Errorf("the case: %d %+v", code, one.ID)
	}
	if code := s.call(t, http.MethodGet, "/api/cases/"+uuid.NewString(), nil, &p); code != http.StatusNotFound {
		t.Errorf("a case that isn't there: %d %+v", code, p)
	}
	if code := s.call(t, http.MethodGet, "/api/cases/not-an-id", nil, &p); code != http.StatusUnprocessableEntity {
		t.Errorf("an ID that isn't one: %d %+v", code, p)
	}

	// A run says which task and case it works for, so its page can link to both: the Architect's
	// its case and what it designs, the Engineer's its task too.
	wi, err := s.agents.Engineer.CreateWorkItem(t.Context(), s.user, engineer.WorkItemInput{RepoID: repo.ID, Title: "Verify the signature", Case: &opened.CaseID})
	if err != nil {
		t.Fatal(err)
	}
	if code := s.call(t, http.MethodPost, "/api/work-items/"+wi.ID.String()+"/run", nil, nil); code != http.StatusOK {
		t.Fatalf("start the Engineer: %d", code)
	}
	var started []api.RunItem
	if code := s.call(t, http.MethodGet, "/api/runs", nil, &started); code != http.StatusOK || len(started) != 2 {
		t.Fatalf("the runs: %d %+v", code, started)
	}
	for _, r := range started {
		switch r.Role {
		case "architect":
			if r.CaseID == nil || *r.CaseID != opened.CaseID || r.DesignTitle != "Verify webhook signatures" {
				t.Errorf("the Architect's run doesn't name its case and design: %+v", r)
			}
		case "engineer":
			if r.WorkItemID == nil || *r.WorkItemID != wi.ID || r.CaseID == nil || *r.CaseID != wi.CaseID || r.WorkItemTitle != wi.Title {
				t.Errorf("the Engineer's run doesn't name its task and case: %+v", r)
			}
		default:
			t.Errorf("a run of %s", r.Role)
		}
	}

	// What the person did is in the audit log, under their name.
	var log struct {
		Entries []struct {
			Action string `json:"action"`
			Actor  string `json:"actorName"`
		} `json:"entries"`
	}
	if code := s.call(t, http.MethodGet, "/api/audit", nil, &log); code != http.StatusOK {
		t.Fatalf("the audit log: %d", code)
	}
	seen := map[string]bool{}
	for _, e := range log.Entries {
		seen[e.Action] = true
	}
	if !seen["repo.add"] || !seen["design.create"] || !seen["work_item.create"] {
		t.Errorf("the audit log lacks what just happened: %+v", log.Entries)
	}
}

// A repository's page reads what holds for its dependency requests without asking, and takes it
// back (D123): the deployment's commands are listed, nothing of the repository's own yet, and
// taking back what isn't there says so.
func TestRepositoryDependencies(t *testing.T) {
	s := newServer(t)
	s.agents.Dependencies.ApproveEverywhere([]string{"go mod download"})
	s.call(t, http.MethodPost, "/test/login", nil, nil)
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var repo runs.Repo
	if code := s.call(t, http.MethodPost, "/api/repos", map[string]any{"name": "billing-api", "remote": dir}, &repo); code != http.StatusOK {
		t.Fatalf("add a repository: %d", code)
	}

	var d dependencies.RepoDecisions
	path := "/api/repos/" + repo.ID.String() + "/dependencies"
	if code := s.call(t, http.MethodGet, path, nil, &d); code != http.StatusOK || d.Commands == nil || len(d.Commands) != 0 ||
		d.Rejections == nil || len(d.Rejections) != 0 || len(d.Everywhere) != 1 || d.Everywhere[0] != "go mod download" {
		t.Errorf("a new repository's dependencies: %d %+v", code, d)
	}
	var p problem
	if code := s.call(t, http.MethodGet, "/api/repos/"+uuid.NewString()+"/dependencies", nil, &p); code != http.StatusNotFound {
		t.Errorf("a repository that isn't there: %d %+v", code, p)
	}
	if code := s.call(t, http.MethodPost, path+"/remove-command", map[string]any{"command": "npm ci"}, &p); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "isn't approved") {
		t.Errorf("removing a command that isn't approved: %d %+v", code, p)
	}
	if code := s.call(t, http.MethodPost, "/api/dependency-requests/"+uuid.NewString()+"/forget", nil, &p); code != http.StatusNotFound {
		t.Errorf("forgetting a rejection that isn't there: %d %+v", code, p)
	}
}

// apiQueue satisfies sources.Queue without doing anything: the endpoints only enqueue.
type apiQueue struct{}

func (apiQueue) EnqueueSourceSync(context.Context, uuid.UUID) error { return nil }
func (apiQueue) EnqueueAppSync(context.Context) error               { return nil }
func (apiQueue) EnqueueRepoSync(context.Context, uuid.UUID) error   { return nil }

// The GitHub App's endpoints (D128): its status needs a session, tells what the server knows of
// the App, and "List now" enqueues the worker's listing of it.
func TestGithubAppEndpoints(t *testing.T) {
	s := newServer(t)
	var p problem
	if code := s.call(t, http.MethodGet, "/api/sources/app", nil, &p); code != http.StatusUnauthorized {
		t.Fatalf("app status without a session: %d", code)
	}
	s.call(t, http.MethodPost, "/test/login", nil, nil)
	var st sources.AppStatus
	if code := s.call(t, http.MethodGet, "/api/sources/app", nil, &st); code != http.StatusOK || !st.Configured ||
		st.Server != "https://github.com" || len(st.Installations) != 0 || st.SyncedAt != nil {
		t.Fatalf("app status: %d %+v", code, st)
	}
	if code := s.call(t, http.MethodPost, "/api/sources/app/sync", nil, nil); code != http.StatusNoContent {
		t.Errorf("list the App now: %d", code)
	}
}
