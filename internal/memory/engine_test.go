package memory

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestGroupOf(t *testing.T) {
	for _, c := range []struct {
		scope      Scope
		ref, owner string
		want       string
	}{
		{Personal, "", "u1", "personal:u1"},
		{Repo, " billing  api ", "", "repo:billing-api"},
		{Team, "", "", "team"},
		{Global, "", "", "global"},
	} {
		if got := groupOf(c.scope, c.ref, c.owner); got != c.want {
			t.Errorf("groupOf(%s, %q, %q) = %q, want %q", c.scope, c.ref, c.owner, got, c.want)
		}
	}
}

// The client speaks the Mem0 service's API (mem0/app.py).
func TestMem0EngineProtocol(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, `{"detail":"Invalid token."}`, http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/facts":
			_, _ = io.WriteString(w, `{"facts":[{"id":"f1","text":"Fact one"},{"id":"f2","text":"Fact two"}]}`)
		case "POST /v1/search":
			_, _ = io.WriteString(w, `{"hits":[{"id":"f2","score":0.8},{"id":"f1","score":0.3}]}`)
		case "PUT /v1/facts/f1", "DELETE /v1/facts/f1":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, `{"detail":"Unknown fact."}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	e := NewMem0Engine(srv.URL+"/", "secret")
	ctx := t.Context()

	facts, err := e.Add(ctx, "Two facts", AddOptions{Group: "team"})
	if err != nil || len(facts) != 2 || facts[1] != (Fact{EngineID: "f2", Text: "Fact two"}) {
		t.Fatalf("add = %+v, %v", facts, err)
	}
	hits, err := e.Search(ctx, "fact", 500)
	if err != nil || len(hits) != 2 || hits[0] != (Hit{EngineID: "f2", Score: 0.8}) {
		t.Fatalf("search = %+v, %v", hits, err)
	}
	if err := e.Update(ctx, "f1", "Fact one, changed"); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(ctx, "f1"); err != nil {
		t.Fatal(err)
	}
	if err := e.Update(ctx, "nope", "x"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("update of an unknown fact = %v, want a 404 error", err)
	}

	want := []string{
		`POST /v1/facts {"group":"team","text":"Two facts","verbatim":false}`,
		`POST /v1/search {"limit":200,"query":"fact"}`,
		`PUT /v1/facts/f1 {"text":"Fact one, changed"}`,
		`DELETE /v1/facts/f1`,
		`PUT /v1/facts/nope {"text":"x"}`,
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}

	if _, err := NewMem0Engine(srv.URL, "wrong").Search(ctx, "x", 1); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("wrong token = %v, want a 401 error", err)
	}
}
