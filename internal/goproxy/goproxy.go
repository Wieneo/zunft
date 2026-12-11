// Package goproxy is the Go module proxy runs use (D65). A run's GOPROXY points here, with
// its token in the path. Requests go on to proxy.golang.org only for module versions the
// repository's go.sum lists, or for modules from well-known code hosts; the company's own
// modules never leave. The checksum database is proxied with the same check, so the go
// command in the run keeps verifying every module.
package goproxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/mod/module"

	"zunft/internal/runs"
)

type Config struct {
	Upstream string   // e.g. https://proxy.golang.org
	SumDB    string   // e.g. https://sum.golang.org (proxy.golang.org doesn't relay it)
	Hosts    []string // new modules only from these hosts
	Private  string   // GOPRIVATE patterns: never forwarded
}

type Proxy struct {
	runs  *runs.Service
	cfg   Config
	rp    *httputil.ReverseProxy // modules
	sumdb *httputil.ReverseProxy // the checksum database
	log   *slog.Logger
}

const sumdbPrefix = "sumdb/sum.golang.org/"

func New(svc *runs.Service, cfg Config, log *slog.Logger) (*Proxy, error) {
	up, err := url.Parse(strings.TrimRight(cfg.Upstream, "/"))
	if err != nil {
		return nil, err
	}
	db, err := url.Parse(strings.TrimRight(cfg.SumDB, "/"))
	if err != nil {
		return nil, err
	}
	return &Proxy{runs: svc, cfg: cfg, rp: forward(up), sumdb: forward(db), log: log}, nil
}

// forward relays requests to target. Nothing of the run's request goes on but the path: no
// token, no headers.
func forward(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			pr.Out.Header = http.Header{"User-Agent": {"zunft-goproxy"}}
		},
		Transport: followRedirects{next: http.DefaultTransport},
	}
}

// maxRedirects is how many redirects the proxy follows for one request.
const maxRedirects = 5

// followRedirects follows the upstream's redirects itself, so the run gets the file, not the
// redirect: proxy.golang.org sends some module zips from Google's storage, which runs can't
// reach. A redirect from HTTPS must stay on HTTPS, and nothing goes on but the User-Agent.
type followRedirects struct{ next http.RoundTripper }

func (f followRedirects) RoundTrip(req *http.Request) (*http.Response, error) {
	for hops := 0; ; hops++ {
		res, err := f.next.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		switch res.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		default:
			return res, nil
		}
		loc := res.Header.Get("Location")
		if loc == "" {
			return res, nil
		}
		_ = res.Body.Close()
		if hops == maxRedirects {
			return nil, errors.New("the upstream redirected too often")
		}
		to, err := req.URL.Parse(loc)
		if err != nil {
			return nil, fmt.Errorf("the upstream redirected to a malformed address: %w", err)
		}
		if to.Scheme != "https" && (to.Scheme != "http" || req.URL.Scheme == "https") {
			return nil, errors.New("the upstream redirected away from HTTPS")
		}
		next := req.Clone(req.Context())
		next.URL, next.Host = to, to.Host
		next.Header = http.Header{"User-Agent": req.Header.Values("User-Agent")}
		req = next
	}
}

// ServeHTTP handles /goproxy/<run token>/<module proxy path>.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Only GET.", http.StatusMethodNotAllowed)
		return
	}
	token, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/goproxy/"), "/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	run, err := p.runs.ActiveRunForToken(r.Context(), token)
	if err != nil {
		http.Error(w, "A token of an active run is required.", http.StatusUnauthorized)
		return
	}
	allowed, why := p.allowed(run, rest)
	if !allowed {
		// In the transcript: an agent asking for something unusual is worth seeing.
		p.runs.Note(r.Context(), run.ID, "Module proxy refused /"+rest+": "+why)
		// 403 makes the go command stop with this message, rather than try elsewhere.
		http.Error(w, why, http.StatusForbidden)
		return
	}
	rp := p.rp
	if db, ok := strings.CutPrefix(rest, sumdbPrefix); ok {
		if db == "supported" {
			// Tells the go command to reach the checksum database through this proxy.
			w.WriteHeader(http.StatusOK)
			return
		}
		rp, rest = p.sumdb, db
	}
	out := r.Clone(context.WithoutCancel(r.Context()))
	out.URL.Path = "/" + rest
	out.URL.RawPath = ""
	out.URL.RawQuery = ""
	rp.ServeHTTP(w, out)
}

// allowed decides whether a request may go on, and says why not.
func (p *Proxy) allowed(run runs.Run, rest string) (bool, string) {
	// The checksum database, through the proxy: tiles and its info carry no module names.
	if db, ok := strings.CutPrefix(rest, sumdbPrefix); ok {
		if lookup, ok := strings.CutPrefix(db, "lookup/"); ok {
			escPath, escVersion, ok := strings.Cut(lookup, "@")
			if !ok {
				return false, "Malformed checksum lookup."
			}
			return p.module(run, escPath, escVersion)
		}
		if db == "supported" || db == "latest" || strings.HasPrefix(db, "tile/") {
			return true, ""
		}
		return false, "Unknown checksum database request."
	}
	if escPath, file, ok := strings.Cut(rest, "/@v/"); ok {
		switch {
		case file == "list":
			return p.module(run, escPath, "")
		case strings.HasSuffix(file, ".info"), strings.HasSuffix(file, ".mod"), strings.HasSuffix(file, ".zip"):
			return p.module(run, escPath, file[:strings.LastIndexByte(file, '.')])
		}
		return false, "Unknown module request."
	}
	if escPath, ok := strings.CutSuffix(rest, "/@latest"); ok {
		return p.module(run, escPath, "")
	}
	return false, "Unknown module request."
}

// module decides for one module (and version, if the request names one).
func (p *Proxy) module(run runs.Run, escPath, escVersion string) (bool, string) {
	path, err := module.UnescapePath(escPath)
	if err != nil {
		return false, "Malformed module path."
	}
	version := ""
	if escVersion != "" {
		if version, err = module.UnescapeVersion(escVersion); err != nil {
			return false, "Malformed module version."
		}
	}
	if p.cfg.Private != "" && module.MatchPrefixPatterns(p.cfg.Private, path) {
		return false, path + " is one of our own modules; runs can't fetch it yet."
	}
	if version != "" && slices.Contains(run.GoModules, path+"@"+version) {
		return true, ""
	}
	host, _, _ := strings.Cut(path, "/")
	if slices.Contains(p.cfg.Hosts, host) {
		return true, ""
	}
	return false, path + " is neither in the repository's go.sum nor on a well-known code host (" + strings.Join(p.cfg.Hosts, ", ") + ")."
}
