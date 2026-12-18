package mcpserver_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/codeprint"
	"zunft/internal/core"
	"zunft/internal/egress"
	"zunft/internal/engineer"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/qa"
	"zunft/internal/runs"
	"zunft/internal/testdb"
	"zunft/internal/web"
)

type noPII struct{}

func (noPII) Find(context.Context, string) ([]egress.Finding, error) { return nil, nil }

func TestWebTools(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{
		Runs:     runs.Config{TokenBudget: 1000, AllowLocalRepos: true},
		Engineer: engineer.Config{Timeout: time.Hour},
		QA:       qa.Config{Timeout: time.Hour},
	}, noQueue{}, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, _ := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "billing-api", Remote: dir})
	wi, _ := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "Add timeouts", Start: true})
	run, token, err := svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}

	pages := http.NewServeMux()
	pages.HandleFunc("/doc", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<html><body><h1>Timeouts</h1><p>Use context.WithTimeout. <a href="/doc/next">Next</a></p></body></html>`)
	})
	pages.HandleFunc("/doc/next", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "Part two.")
	})
	pageSrv := httptest.NewTLSServer(pages)
	defer pageSrv.Close()
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"url":"`+pageSrv.URL+`/doc","title":"Timeouts","content":"Use context.WithTimeout."}]}`)
	}))
	defer search.Close()
	client, err := web.NewClient(web.ClientConfig{AllowPrivate: true, TLS: pageSrv.Client().Transport.(*http.Transport).TLSClientConfig})
	if err != nil {
		t.Fatal(err)
	}
	judge := func(context.Context, string, []egress.Term) (bool, string, error) { return true, "Generic.", nil }
	tools := &mcpserver.WebTools{
		Checker: &egress.Checker{PII: noPII{}, Names: egress.NewStore(pool), Code: codeprint.NewStore(pool), Judge: judge},
		Search:  &web.SearXNG{URL: search.URL},
		Client:  client, DocHosts: []string{"pkg.go.dev"}, Budget: 5,
	}
	srv := httptest.NewServer(mcpserver.RunHandler(svc, mem, tools, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)
	s, err := connect(t, srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	list, _ := s.ListTools(t.Context(), nil)
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, " "); !strings.Contains(got, "search_web") || !strings.Contains(got, "fetch_page") || strings.Contains(got, "search_code") {
		t.Errorf("tools = %s: want search_web and fetch_page, no search_code without Sourcegraph", got)
	}

	steps := []struct {
		tool    string
		args    map[string]any
		ok      bool
		inReply string
	}{
		{"search_web", map[string]any{"query": "go context timeout"}, true, "/doc"},
		{"fetch_page", map[string]any{"url": pageSrv.URL + "/doc"}, true, "context.WithTimeout"},
		{"fetch_page", map[string]any{"url": pageSrv.URL + "/doc/next"}, true, "Part two."}, // a link on the page
		{"fetch_page", map[string]any{"url": pageSrv.URL + "/other"}, false, ""},            // made up
		{"search_web", map[string]any{"query": "billing-api timeouts"}, false, ""},          // our repository, as code writes it
		{"search_web", map[string]any{"query": "go context deadline"}, false, ""},           // over budget
	}
	for i, st := range steps {
		out, isErr := call(t, s, st.tool, st.args)
		if isErr == st.ok {
			t.Errorf("step %d %s(%v): error = %v, want ok = %v", i+1, st.tool, st.args, isErr, st.ok)
		}
		if st.inReply != "" && !strings.Contains(strings.Join(strings.Fields(toString(out)), " "), st.inReply) {
			t.Errorf("step %d: reply lacks %q: %v", i+1, st.inReply, out)
		}
	}

	var audited []string
	rows, err := pool.Query(t.Context(), `SELECT action FROM audit_log WHERE actor_id = $1 ORDER BY id`, run.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		audited = append(audited, a)
	}
	if got := strings.Join(audited, " "); got != "web.search web.fetch web.fetch web.refused web.refused" {
		t.Errorf("audit = %s", got)
	}
}

func toString(v any) string {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case string:
			b.WriteString(x + " ")
		}
	}
	walk(v)
	return b.String()
}
