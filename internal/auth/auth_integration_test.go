package auth_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"zunft/internal/auth"
	"zunft/internal/config"
	"zunft/internal/core"
	"zunft/internal/testdb"
)

// idp is an identity provider for the tests: discovery, keys, a token endpoint that signs an ID
// token with whatever nonce the test gives it, and userinfo.
type idp struct {
	*httptest.Server
	key *rsa.PrivateKey
	mu  sync.Mutex
	// What the next ID token says.
	nonce  string
	claims map[string]any
}

func newIDP(t *testing.T) *idp {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &idp{key: key}
	b64 := base64.RawURLEncoding.EncodeToString
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/keys", "userinfo_endpoint": p.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "test",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		p.mu.Lock()
		claims := map[string]any{
			"iss": p.URL, "aud": "zunft", "sub": "lena", "nonce": p.nonce,
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		}
		for k, v := range p.claims {
			claims[k] = v
		}
		p.mu.Unlock()
		header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "test", "typ": "JWT"})
		body, _ := json.Marshal(claims)
		signed := b64(header) + "." + b64(body)
		sum := sha256.Sum256([]byte(signed))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": signed + "." + b64(sig)})
	})
	// Some providers send groups only here.
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"sub": "lena", "groups": []string{"platform"}})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *idp) next(nonce string, claims map[string]any) {
	p.mu.Lock()
	p.nonce, p.claims = nonce, claims
	p.mu.Unlock()
}

// app is Zunft's login as cmd/zunft wires it, with a page that says who is logged in.
type app struct {
	*httptest.Server
	idp    *idp
	client *http.Client // keeps the session cookie, follows no redirects
}

func newApp(t *testing.T) *app {
	t.Helper()
	pool := testdb.New(t)
	p := newIDP(t)
	insecure := false
	cfg := config.Config{
		BaseURL: "http://zunft.test", SessionTTL: time.Hour, SessionIdle: time.Hour, CookieSecure: &insecure,
		OIDCIssuer: p.URL, OIDCClientID: "zunft", OIDCScopes: []string{"openid", "profile", "email"}, OIDCGroupsClaim: "groups",
	}
	c := core.New(pool, slog.Default())
	sm := auth.NewSessionManager(pool, cfg)
	oidc, err := auth.NewOIDC(t.Context(), cfg, c, sm, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(sm.LoadAndSave, auth.Middleware(sm, c, slog.Default()))
	oidc.Routes(r)
	r.Get("/whoami", func(w http.ResponseWriter, r *http.Request) {
		u, ok := core.UserFrom(r.Context())
		if !ok {
			http.Error(w, "nobody", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(u)
	})
	r.Post("/logout", func(w http.ResponseWriter, r *http.Request) { _ = auth.Logout(r.Context(), sm) })
	// A session for a user Zunft doesn't know (any more).
	r.Post("/ghost", func(w http.ResponseWriter, r *http.Request) { _ = auth.Login(r.Context(), sm, uuid.New()) })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	return &app{Server: srv, idp: p, client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
}

func (a *app) do(t *testing.T, method, path string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, a.URL+path, nil)
	res, err := a.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

// whoami is the logged-in user, or nil.
func (a *app) whoami(t *testing.T) *core.User {
	t.Helper()
	res := a.do(t, http.MethodGet, "/whoami")
	if res.StatusCode != http.StatusOK {
		return nil
	}
	var u core.User
	if err := json.NewDecoder(res.Body).Decode(&u); err != nil {
		t.Fatal(err)
	}
	return &u
}

// start begins a login and returns what Zunft sent the identity provider.
func (a *app) start(t *testing.T) url.Values {
	t.Helper()
	res := a.do(t, http.MethodGet, "/auth/oidc/login")
	to, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != http.StatusFound || !strings.HasPrefix(to.String(), a.idp.URL+"/authorize") {
		t.Fatalf("login: %d to %q, %v", res.StatusCode, res.Header.Get("Location"), err)
	}
	return to.Query()
}

// A login through the identity provider: Zunft sends state, nonce and a PKCE challenge, checks
// all three on the way back, and the person is logged in with their name, email and groups.
func TestLogin(t *testing.T) {
	a := newApp(t)
	if u := a.whoami(t); u != nil {
		t.Fatalf("logged in before the login: %+v", u)
	}
	q := a.start(t)
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" ||
		q.Get("client_id") != "zunft" || q.Get("redirect_uri") != "http://zunft.test/auth/oidc/callback" {
		t.Fatalf("what Zunft asks the identity provider: %v", q)
	}
	a.idp.next(q.Get("nonce"), map[string]any{"email": "lena@example.org", "name": "Lena Hoffmann"})
	res := a.do(t, http.MethodGet, "/auth/oidc/callback?code=c&state="+url.QueryEscape(q.Get("state")))
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/" {
		t.Fatalf("callback: %d to %q", res.StatusCode, res.Header.Get("Location"))
	}
	u := a.whoami(t)
	if u == nil || u.DisplayName != "Lena Hoffmann" || u.Email != "lena@example.org" || !slices.Equal(u.Groups, []string{"platform"}) {
		t.Fatalf("logged in as %+v; the groups come from userinfo when the ID token has none", u)
	}

	// The callback's state is good once.
	res = a.do(t, http.MethodGet, "/auth/oidc/callback?code=c&state="+url.QueryEscape(q.Get("state")))
	if !strings.HasPrefix(res.Header.Get("Location"), "/login?error=") {
		t.Errorf("a callback replayed: %d to %q", res.StatusCode, res.Header.Get("Location"))
	}

	a.do(t, http.MethodPost, "/logout")
	if u := a.whoami(t); u != nil {
		t.Errorf("still logged in after logout: %+v", u)
	}
}

// A login that doesn't come back as it left is refused, and nobody is logged in.
func TestLoginRefused(t *testing.T) {
	for name, callback := range map[string]func(a *app, q url.Values) string{
		"another state": func(a *app, q url.Values) string {
			a.idp.next(q.Get("nonce"), nil)
			return "/auth/oidc/callback?code=c&state=forged"
		},
		"another nonce": func(a *app, q url.Values) string {
			a.idp.next("forged", nil)
			return "/auth/oidc/callback?code=c&state=" + url.QueryEscape(q.Get("state"))
		},
		"an error from the identity provider": func(a *app, q url.Values) string {
			return "/auth/oidc/callback?error=access_denied&state=" + url.QueryEscape(q.Get("state"))
		},
		"a token for another client": func(a *app, q url.Values) string {
			a.idp.next(q.Get("nonce"), map[string]any{"aud": "someone-else"})
			return "/auth/oidc/callback?code=c&state=" + url.QueryEscape(q.Get("state"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp(t)
			res := a.do(t, http.MethodGet, callback(a, a.start(t)))
			if res.StatusCode != http.StatusFound || !strings.HasPrefix(res.Header.Get("Location"), "/login?error=") {
				t.Errorf("callback: %d to %q, want the login page with an error", res.StatusCode, res.Header.Get("Location"))
			}
			if u := a.whoami(t); u != nil {
				t.Errorf("logged in as %+v", u)
			}
		})
	}
}

// A session of a user Zunft doesn't know is ended instead of trusted.
func TestSessionOfUnknownUser(t *testing.T) {
	a := newApp(t)
	a.do(t, http.MethodPost, "/ghost")
	if u := a.whoami(t); u != nil {
		t.Fatalf("a session of an unknown user is logged in as %+v", u)
	}
	u, _ := url.Parse(a.URL)
	for _, c := range a.client.Jar.Cookies(u) {
		if c.Name == "zunft_session" && c.Value != "" {
			t.Errorf("the session of an unknown user is kept: %v", c)
		}
	}
}
