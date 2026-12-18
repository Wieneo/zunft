package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"zunft/internal/config"
	"zunft/internal/testdb"
)

// freeAddr is a local address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// The process starts as a server, as a worker and as both: the services are put together, the
// listeners of its role answer, and it ends without an error when it is told to stop. Nothing
// else runs the wiring, so a service left nil or a route nobody serves would show first in a
// deployment.
func TestStarts(t *testing.T) {
	pool := testdb.New(t)
	// An identity provider that can be discovered; nobody logs in here.
	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": idp.URL, "authorization_endpoint": idp.URL + "/authorize", "token_endpoint": idp.URL + "/token",
			"jwks_uri": idp.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	t.Cleanup(idp.Close)

	// What each role serves, by listener: "api" is the port of the UI and the API, "internal"
	// the one runs talk to. 401: it is served, and wants a token. 404: nothing serves the path
	// in this role.
	type probe struct {
		listener, path string
		status         int
	}
	// The git proxy, on workers: it wants a run's token before it looks for the repository.
	const gitRefs = "/git/demo.git/info/refs?service=git-upload-pack"
	for cmd, probes := range map[string][]probe{
		"serve": {{"api", "/healthz", 200}, {"api", "/readyz", 200}, {"api", "/api/me", 401}, {"ops", "/healthz", 200}, {"internal", "/llm/v1/models", 401}, {"internal", gitRefs, 404}},
		"work":  {{"ops", "/healthz", 200}, {"ops", "/metrics", 200}, {"internal", gitRefs, 401}, {"internal", "/llm/v1/models", 404}},
		"dev":   {{"api", "/healthz", 200}, {"ops", "/healthz", 200}, {"internal", "/llm/v1/models", 401}, {"internal", gitRefs, 401}, {"internal", "/fake-jira/rest/api/2/serverInfo", 401}},
	} {
		t.Run(cmd, func(t *testing.T) {
			addrs := map[string]string{"api": freeAddr(t), "internal": freeAddr(t), "ops": freeAddr(t)}
			for k, v := range map[string]string{
				"ZUNFT_DATABASE_URL": pool.Config().ConnString(), "ZUNFT_BASE_URL": "http://" + addrs["api"],
				"ZUNFT_ADDR": addrs["api"], "ZUNFT_INTERNAL_ADDR": addrs["internal"], "ZUNFT_OPS_ADDR": addrs["ops"],
				"ZUNFT_OIDC_ISSUER": idp.URL, "ZUNFT_OIDC_CLIENT_ID": "zunft", "ZUNFT_OIDC_CLIENT_SECRET": "secret",
				"ZUNFT_MEM0_URL": "http://127.0.0.1:1", "ZUNFT_MEM0_TOKEN": "token",
				"ZUNFT_LLM_URL": "fake", "ZUNFT_RUN_BACKEND": "none", "ZUNFT_FAKE_JIRA": "true",
				"ZUNFT_SECRET_KEY": "sfo47lojTEcM7UHP+rbygEL4npLsnqee6w7kSa2TKK4=", "ZUNFT_REPO_CACHE": t.TempDir(),
			} {
				t.Setenv(k, v)
			}
			cfg, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			z, err := build(cmd, cfg, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			go func() { ended <- z.run(ctx) }()

			get := func(p probe) (int, error) {
				res, err := http.Get("http://" + addrs[p.listener] + p.path)
				if err != nil {
					return 0, err
				}
				defer res.Body.Close()
				return res.StatusCode, nil
			}
			for _, p := range probes {
				deadline := time.Now().Add(30 * time.Second)
				for {
					status, err := get(p)
					if err == nil && status == p.status {
						break
					}
					select {
					case err := <-ended:
						t.Fatalf("the process ended while starting: %v", err)
					default:
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s%s: status %d, %v; want %d", p.listener, p.path, status, err, p.status)
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			if cmd == "work" {
				// A worker has no port for people.
				if _, err := get(probe{listener: "api", path: "/healthz"}); err == nil {
					t.Error("a worker serves the API's port")
				}
			}

			stop()
			select {
			case err := <-ended:
				if err != nil {
					t.Errorf("told to stop, it ended with: %v", err)
				}
			case <-time.After(60 * time.Second):
				t.Error("told to stop, it still runs after a minute")
			}
		})
	}
}
