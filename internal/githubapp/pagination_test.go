package githubapp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"zunft/internal/githubapp"
)

// TestInstallationPagination: the App's installation listing and its repositories' listing page
// through the Link header (D128) — a server with two pages each, something the fake GitHub never
// grows into.
func TestInstallationPagination(t *testing.T) {
	repo := func(id int64, name string) map[string]any {
		return map[string]any{
			"id": id, "name": name, "full_name": "example-org/" + name,
			"owner": map[string]string{"login": "example-org"}, "clone_url": "https://github.com/example-org/" + name + ".git",
			"default_branch": "main",
		}
	}
	install := func(id int64, org string) map[string]any {
		return map[string]any{
			"id": id, "account": map[string]string{"login": org, "type": "Organization"},
			"repository_selection": "all", "html_url": "https://github.com/" + org,
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/app/installations", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(t, w, http.StatusOK, []any{install(2, "second-org")}, "")
			return
		}
		writeJSON(t, w, http.StatusOK, []any{install(1, "first-org")},
			fmt.Sprintf("<%s>; rel=\"next\"", "/api/v3/app/installations?per_page=100&page=2"))
	})
	mux.HandleFunc("POST /api/v3/app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusCreated, map[string]any{"token": "ghs_page", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}, "")
	})
	mux.HandleFunc("GET /api/v3/installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writeJSON(t, w, http.StatusOK, map[string]any{"total_count": 3, "repositories": []any{repo(3, "c")}}, "")
			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"total_count": 3, "repositories": []any{repo(1, "a"), repo(2, "b")}},
			fmt.Sprintf("<%s>; rel=\"next\"", "/api/v3/installation/repositories?per_page=100&page=2"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	app, err := githubapp.New(githubapp.Config{AppID: 1, Key: mustKey(t), Server: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	ins, err := app.Installations(ctx)
	if err != nil || len(ins) != 2 || ins[0].Account != "first-org" || ins[1].ID != 2 {
		t.Fatalf("installations: %+v, %v", ins, err)
	}
	repos, err := app.InstallationRepos(ctx, 1)
	if err != nil || len(repos) != 3 || repos[0].Name != "a" || repos[2].Name != "c" {
		t.Fatalf("repos: %+v, %v", repos, err)
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, code int, v any, link string) {
	t.Helper()
	if link != "" {
		w.Header().Set("Link", link)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Error(err)
	}
}
