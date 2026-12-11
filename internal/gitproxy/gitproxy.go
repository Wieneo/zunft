// Package gitproxy is the read-only git server runs clone from. A run authenticates with its
// token and may fetch only its own repository, a Compactor run also those its briefing names
// (D90); pushes are refused. The proxy adds the credential for the real remote, which never
// enters the sandbox.
package gitproxy

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/cgi"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"zunft/internal/core"
	"zunft/internal/gitauth"
	"zunft/internal/runs"
)

type Proxy struct {
	runs *runs.Service
	// auth is each repository's credential for its remote; runs never see it.
	auth gitauth.Lookup
	git  string // the git binary, for local repositories
	log  *slog.Logger
}

func New(svc *runs.Service, auth gitauth.Lookup, log *slog.Logger) *Proxy {
	git, _ := exec.LookPath("git")
	return &Proxy{runs: svc, auth: auth, git: git, log: log}
}

// ServeHTTP handles /git/<repo>.git/info/refs?service=git-upload-pack and
// /git/<repo>.git/git-upload-pack: the two requests of a fetch over git's HTTP protocol.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/git/"), ".git/")
	if !ok || name == "" {
		http.NotFound(w, r)
		return
	}
	fetch := (r.Method == http.MethodGet && rest == "info/refs" && r.URL.Query().Get("service") == "git-upload-pack") ||
		(r.Method == http.MethodPost && rest == "git-upload-pack")
	if !fetch {
		http.Error(w, "Only fetching is allowed.", http.StatusForbidden)
		return
	}

	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if _, pw, ok := r.BasicAuth(); ok {
		token = pw
	}
	run, err := p.runs.ActiveRunForToken(r.Context(), token)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="zunft"`)
		http.Error(w, "A token of an active run is required.", http.StatusUnauthorized)
		return
	}
	repo, err := p.runs.RepoByName(r.Context(), name)
	if errors.Is(err, core.ErrNotFound) {
		http.Error(w, "This run may only fetch its own repository and those its briefing names.", http.StatusForbidden)
		return
	}
	if err != nil {
		p.log.Error("git proxy: repo", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// Its own repository; a Compactor run also those related to it (D90), each fetch noted.
	if repo.ID != run.RepoID {
		ok, err := p.runs.MayFetch(r.Context(), run, repo.ID)
		if err != nil {
			p.log.Error("git proxy: may fetch", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "This run may only fetch its own repository and those its briefing names.", http.StatusForbidden)
			return
		}
		if rest == "info/refs" {
			if err := p.runs.RecordFetch(r.Context(), run, repo); err != nil {
				p.log.Warn("git proxy: record the fetch", "run", run.ID, "repo", repo.Name, "err", err)
			}
		}
	}
	r.Header.Del("Authorization")

	if filepath.IsAbs(repo.Remote) {
		p.local(w, r, repo.Remote, rest)
		return
	}
	var cred gitauth.Credential
	if p.auth != nil {
		if cred, err = p.auth(r.Context(), repo.ID); err != nil {
			p.log.Error("git proxy: credential", "repo", repo.Name, "err", err)
			http.Error(w, "The repository's credential can't be read.", http.StatusInternalServerError)
			return
		}
	}
	p.remote(w, r, repo.Remote, rest, cred)
}

// local serves a repository on this machine with git's own http-backend, with pushing
// switched off as well. For development only.
func (p *Proxy) local(w http.ResponseWriter, r *http.Request, dir, rest string) {
	if p.git == "" {
		http.Error(w, "git is not installed.", http.StatusInternalServerError)
		return
	}
	path := "/" + rest
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		path = "/.git" + path // a working copy rather than a bare repository
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = path
	h := &cgi.Handler{
		Path: p.git,
		Args: []string{"http-backend"},
		Root: "/",
		Env: []string{
			"GIT_PROJECT_ROOT=" + dir,
			"GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_COUNT=2",
			"GIT_CONFIG_KEY_0=http.receivepack", "GIT_CONFIG_VALUE_0=false",
			"GIT_CONFIG_KEY_1=uploadpack.allowFilter", "GIT_CONFIG_VALUE_1=true",
		},
		Logger: slog.NewLogLogger(p.log.Handler(), slog.LevelWarn),
	}
	h.ServeHTTP(w, r2)
}

// remote forwards the fetch to the real remote, with Zunft's credential.
func (p *Proxy) remote(w http.ResponseWriter, r *http.Request, remote, rest string, cred gitauth.Credential) {
	target, err := url.Parse(strings.TrimSuffix(remote, "/"))
	if err != nil || target.Scheme != "https" {
		http.Error(w, "The repository's remote is not an https URL.", http.StatusInternalServerError)
		return
	}
	if !strings.HasSuffix(target.Path, ".git") {
		target.Path += ".git"
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = target.Scheme, target.Host
			pr.Out.URL.Path = target.Path + "/" + rest
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			if cred.Token != "" {
				pr.Out.SetBasicAuth(cred.Username, cred.Token)
			}
		},
		FlushInterval: -1,
	}
	rp.ServeHTTP(w, r)
}
