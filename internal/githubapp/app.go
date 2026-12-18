// Package githubapp is Zunft's GitHub App (D33): the tokens it requests for each repository and
// what it does on GitHub with them. Fetching gets a read-only token; only the outbox asks for one
// that can write, and only after an engineer's ack (D14). GitHub doesn't enforce that split, our
// code does: whoever holds the App's key could request any of its permissions.
package githubapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
)

type Config struct {
	// AppID is the App's ID, from its settings page.
	AppID int64
	// Key is the App's private key, PEM.
	Key []byte
	// Server is the GitHub the App lives on: https://github.com, or a GitHub Enterprise server.
	Server string
	// HTTP is the client for GitHub's API; nil for a default with a timeout.
	HTTP *http.Client
}

type App struct {
	id     int64
	key    *rsa.PrivateKey
	server *url.URL
	api    string
	http   *http.Client

	mu sync.Mutex
	// installs caches each repository's installation; 0 means the App isn't installed there.
	installs map[string]install
	tokens   map[tokenKey]token
}

type install struct {
	id  int64
	at  time.Time
	err error
}

type tokenKey struct {
	repo  string
	write bool
}

type token struct {
	value   string
	expires time.Time
}

func New(c Config) (*App, error) {
	key, err := parseKey(c.Key)
	if err != nil {
		return nil, fmt.Errorf("the GitHub App's key: %w", err)
	}
	if c.AppID <= 0 {
		return nil, errors.New("the GitHub App's ID is missing")
	}
	server, err := url.Parse(strings.TrimRight(c.Server, "/"))
	if err != nil || server.Host == "" {
		return nil, fmt.Errorf("the GitHub server %q isn't a URL", c.Server)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &App{
		id: c.AppID, key: key, server: server, api: APIURL(server.String()), http: client,
		installs: map[string]install{}, tokens: map[tokenKey]token{},
	}, nil
}

// APIURL is a GitHub server's REST API: api.github.com for github.com, /api/v3/ on any other.
func APIURL(server string) string {
	u, err := url.Parse(server)
	if err == nil && strings.EqualFold(u.Host, "github.com") {
		return "https://api.github.com/"
	}
	return strings.TrimRight(server, "/") + "/api/v3/"
}

func parseKey(raw []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("not PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return rk, nil
}

// Server is the GitHub the App lives on, e.g. https://github.com.
func (a *App) Server() string { return a.server.String() }

// Public says the App lives on github.com, not on a GitHub Enterprise server. github.com fetches
// the pictures in a comment itself and serves them from its own proxy, so a picture at a public
// address reaches every reader, and no reader's browser asks that address. Neither is sure of
// an Enterprise server (D149).
func (a *App) Public() bool { return strings.EqualFold(a.server.Host, "github.com") }

// AppID is the App's own ID, as GitHub knows it.
func (a *App) AppID() int64 { return a.id }

// Repo is a repository on the App's server: owner and name.
type Repo struct {
	Owner, Name string
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Covers says which repository on the App's server a remote is, if it is one.
func (a *App) Covers(remote string) (Repo, bool) {
	u, err := url.Parse(remote)
	if err != nil || !strings.EqualFold(u.Scheme, a.server.Scheme) || !strings.EqualFold(u.Host, a.server.Host) {
		return Repo{}, false
	}
	prefix := strings.TrimRight(a.server.Path, "/") + "/"
	if !strings.HasPrefix(u.Path, prefix) {
		return Repo{}, false
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(strings.TrimPrefix(u.Path, prefix), "/"), ".git"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Repo{}, false
	}
	return Repo{Owner: parts[0], Name: parts[1]}, true
}

// ErrNotInstalled: the App isn't installed on the repository; Zunft falls back to other
// credentials there.
var ErrNotInstalled = errors.New("the GitHub App isn't installed on this repository")

// Permissions of the tokens: reading for fetching, checks and logs; writing only for the outbox.
var (
	readPermissions = map[string]string{
		"metadata": "read", "contents": "read", "pull_requests": "read", "checks": "read", "actions": "read", "statuses": "read",
	}
	writePermissions = map[string]string{
		"metadata": "read", "contents": "write", "pull_requests": "write",
	}
)

// Token is an installation token for one repository, read-only unless write; cached until
// shortly before it expires.
func (a *App) Token(ctx context.Context, r Repo, write bool) (string, error) {
	key := tokenKey{repo: strings.ToLower(r.String()), write: write}
	a.mu.Lock()
	t, ok := a.tokens[key]
	a.mu.Unlock()
	if ok && time.Until(t.expires) > 5*time.Minute {
		return t.value, nil
	}
	id, err := a.installation(ctx, r)
	if err != nil {
		return "", err
	}
	perms := readPermissions
	if write {
		perms = writePermissions
	}
	tok, expires, err := a.installationToken(ctx, id, perms, []string{r.Name})
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.tokens[key] = token{value: tok, expires: expires}
	a.mu.Unlock()
	return tok, nil
}

// installationToken asks GitHub for an installation token: for named repositories (fetching, the
// outbox), or for the whole installation when repositories is nil (listing its repositories,
// D128).
func (a *App) installationToken(ctx context.Context, id int64, perms map[string]string, repositories []string) (string, time.Time, error) {
	body := map[string]any{"permissions": perms}
	if repositories != nil {
		body["repositories"] = repositories
	}
	raw, _ := json.Marshal(body)
	var res struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := a.asApp(ctx, http.MethodPost, fmt.Sprintf("app/installations/%d/access_tokens", id), raw, &res); err != nil {
		return "", time.Time{}, fmt.Errorf("a token for installation %d: %w", id, err)
	}
	if res.Token == "" {
		return "", time.Time{}, fmt.Errorf("GitHub gave no token for installation %d", id)
	}
	return res.Token, res.ExpiresAt, nil
}

// installation finds the App's installation for a repository; it's remembered for an hour, and
// for five minutes that there is none.
func (a *App) installation(ctx context.Context, r Repo) (int64, error) {
	key := strings.ToLower(r.String())
	a.mu.Lock()
	in, ok := a.installs[key]
	a.mu.Unlock()
	if ok && (in.id != 0 && time.Since(in.at) < time.Hour || in.id == 0 && time.Since(in.at) < 5*time.Minute) {
		if in.id == 0 {
			return 0, in.err
		}
		return in.id, nil
	}
	var res struct {
		ID int64 `json:"id"`
	}
	err := a.asApp(ctx, http.MethodGet, fmt.Sprintf("repos/%s/%s/installation", url.PathEscape(r.Owner), url.PathEscape(r.Name)), nil, &res)
	var status *statusError
	switch {
	case errors.As(err, &status) && status.code == http.StatusNotFound:
		err = ErrNotInstalled
	case err != nil:
		return 0, err // not remembered: GitHub may be down
	}
	a.mu.Lock()
	a.installs[key] = install{id: res.ID, at: time.Now(), err: err}
	a.mu.Unlock()
	return res.ID, err
}

type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return fmt.Sprintf("GitHub answered %d: %s", e.code, e.msg) }

// asApp calls GitHub's API as the App itself, with a JWT.
func (a *App) asApp(ctx context.Context, method, path string, body []byte, out any) error {
	_, err := a.asAppResp(ctx, method, path, body, out)
	return err
}

// asAppResp is asApp, and whether the response's Link header points to a next page.
func (a *App) asAppResp(ctx context.Context, method, path string, body []byte, out any) (bool, error) {
	jwt, err := a.jwt(time.Now())
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.api+path, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "zunft")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.http.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		return false, &statusError{code: res.StatusCode, msg: e.Message}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return false, err
	}
	return hasNext(res), nil
}

// hasNext reports whether the response's Link header has a next page.
func hasNext(res *http.Response) bool {
	for _, link := range res.Header.Values("Link") {
		for _, part := range strings.Split(link, ",") {
			if strings.Contains(part, `rel="next"`) {
				return true
			}
		}
	}
	return false
}

// jwt is the App's token for its own API calls: valid ten minutes at most, issued a minute
// early against clock drift.
func (a *App) jwt(now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{
		"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": strconv.FormatInt(a.id, 10),
	})
	signed := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signed + "." + enc.EncodeToString(sig), nil
}

// Client is a GitHub API client for one repository, with a read-only token unless write.
func (a *App) Client(ctx context.Context, r Repo, write bool) (*github.Client, error) {
	tok, err := a.Token(ctx, r, write)
	if err != nil {
		return nil, err
	}
	return a.clientWithToken(tok), nil
}

// clientWithToken is a GitHub API client authenticated with an installation token; on GitHub
// Enterprise its base is the App's server.
func (a *App) clientWithToken(tok string) *github.Client {
	opts := []github.ClientOptionsFunc{github.WithHTTPClient(a.http), github.WithUserAgent("zunft"), github.WithAuthToken(tok)}
	if !strings.EqualFold(a.server.Host, "github.com") {
		opts = append(opts, github.WithEnterpriseURLs(a.server.String(), a.server.String()))
	}
	cl, _ := github.NewClient(opts...)
	return cl
}
