package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false, "::ffff:10.0.0.1": false,
	} {
		if got := Public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Public(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestAllowed(t *testing.T) {
	c, err := NewClient(ClientConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for addr, ok := range map[string]bool{
		"https://pkg.go.dev/context":                  true,
		"http://pkg.go.dev/context":                   false,
		"https://user:pw@example.com/":                false,
		"https://api.openai.com/v1/models":            false,
		"https://x.openai.azure.com/openai":           false,
		"https://10.0.0.1/":                           false,
		"https://bedrock-runtime.amazonaws.com.evil/": true, // not the provider's domain
	} {
		u, _ := url.Parse(addr)
		if err := c.Allowed(u, false); (err == nil) != ok {
			t.Errorf("Allowed(%s) = %v, want ok=%v", addr, err, ok)
		}
	}
}

// A name that resolves to an internal address is refused when connecting.
func TestDialGuard(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "internal") }))
	defer srv.Close()
	c, err := NewClient(ClientConfig{})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(strings.Replace(srv.URL, "127.0.0.1", "localhost", 1))
	_, err = c.Get(t.Context(), u, "")
	if !errors.Is(err, ErrDenied) {
		t.Errorf("Get(%s) = %v, want refused", u, err)
	}
}

func testClient(t *testing.T, srv *httptest.Server) *Client {
	c, err := NewClient(ClientConfig{AllowPrivate: true, TLS: srv.Client().Transport.(*http.Transport).TLSClientConfig})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFetch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/doc", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head><title>context package</title></head><body>
<nav><a href="/">Home</a> <a href="https://elsewhere.example/x">Elsewhere</a></nav>
<article><h1>WithTimeout</h1><p>WithTimeout returns WithDeadline(parent, time.Now().Add(timeout)). Canceling this context releases resources associated with it, so code should call cancel as soon as the operations running in this Context complete.</p>
<pre><code>ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
defer cancel()</code></pre><p>See <a href="/doc/deadline#x">WithDeadline</a>.</p></article>
<script>alert(1)</script></body></html>`)
	})
	mux.HandleFunc("/file.go", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "package context\n")
	})
	mux.HandleFunc("/img", func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "image/png") })
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	c := testClient(t, srv)

	u, _ := url.Parse(srv.URL + "/doc")
	p, err := c.Fetch(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Text, "context.WithTimeout(context.Background()") || strings.Contains(p.Text, "alert(1)") || p.Title != "context package" {
		t.Errorf("page = %q / %q", p.Title, p.Text)
	}
	if !strings.Contains(p.Text, "("+srv.URL+"/doc/deadline#x)") {
		t.Errorf("relative links must resolve against the page: %q", p.Text)
	}
	links := strings.Join(p.Links, " ")
	if !strings.Contains(links, srv.URL+"/doc/deadline") || strings.Contains(links, "elsewhere") || strings.Contains(links, "#x") {
		t.Errorf("links = %v: want same-host links only, without fragments", p.Links)
	}
	u, _ = url.Parse(srv.URL + "/file.go")
	if p, err := c.Fetch(t.Context(), u); err != nil || p.Text != "package context\n" {
		t.Errorf("text file = %q, %v", p.Text, err)
	}
	u, _ = url.Parse(srv.URL + "/img")
	if _, err := c.Fetch(t.Context(), u); err == nil {
		t.Error("an image must be refused")
	}
}

func TestSearXNG(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" || r.URL.Query().Get("q") != "go context" {
			http.Error(w, "bad request", 400)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{"url":"https://pkg.go.dev/context","title":"context","content":"Package context"},{"url":"http://insecure.example/","title":"x","content":""}]}`)
	}))
	defer srv.Close()
	res, err := (&SearXNG{URL: srv.URL}).Search(t.Context(), "go context", 8)
	if err != nil || len(res) != 1 || res[0].URL != "https://pkg.go.dev/context" {
		t.Errorf("Search = %+v, %v (http results dropped)", res, err)
	}
}

func TestSourcegraph(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("q"), "count:") {
			http.Error(w, "no count", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: progress\ndata: {\"done\":false}\n\n")
		fmt.Fprint(w, `event: matches`+"\n"+`data: [{"type":"content","repository":"github.com/golang/go","path":"src/context/context.go","commit":"abc123","chunkMatches":[{"content":"func WithTimeout(parent Context, timeout time.Duration) (Context, CancelFunc) {","contentStart":{"line":692}}]},{"type":"content","repository":"gitlab.com/x/y","path":"a b.go","lineMatches":[{"line":"x","lineNumber":0}]}]`+"\n\n")
		fmt.Fprint(w, "event: done\ndata: {}\n\n")
	}))
	defer srv.Close()
	res, err := (&Sourcegraph{URL: srv.URL, Client: testClient(t, srv)}).Search(t.Context(), "WithTimeout lang:go", 10)
	if err != nil || len(res) != 2 {
		t.Fatalf("Search = %+v, %v", res, err)
	}
	if res[0].Line != 693 || res[0].URL != "https://raw.githubusercontent.com/golang/go/abc123/src/context/context.go" || !strings.HasPrefix(res[0].Preview, "func WithTimeout") {
		t.Errorf("github hit = %+v", res[0])
	}
	if res[1].URL != srv.URL+"/gitlab.com/x/y@HEAD/-/raw/a%20b.go" {
		t.Errorf("other hit = %+v", res[1])
	}
}

// A search that runs longer than its timeout is a timeout, not an outage.
func TestSourcegraphTimeout(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: progress\ndata: {\"done\":false}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // stream without finishing, so only the timeout ends the search
	}))
	defer srv.Close()
	_, err := (&Sourcegraph{URL: srv.URL, Client: testClient(t, srv), Timeout: 100 * time.Millisecond}).Search(t.Context(), "WithTimeout lang:go", 10)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Search: %v, want a timeout", err)
	}
}

func TestBrave(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Subscription-Token") != "brave-key" || r.URL.Path != "/res/v1/web/search" || r.URL.Query().Get("q") != "go context" {
			http.Error(w, "unauthorized", 401)
			return
		}
		_, _ = io.WriteString(w, `{"web":{"results":[{"title":"<strong>context</strong> package","url":"https://pkg.go.dev/context","description":"Package <strong>context</strong> defines"}]}}`)
	}))
	defer srv.Close()
	b := &Brave{Key: "brave-key", URL: srv.URL, Client: testClient(t, srv)}
	res, err := b.Search(t.Context(), "go context", 8)
	if err != nil || len(res) != 1 || res[0].Title != "context package" || res[0].Snippet != "Package context defines" {
		t.Errorf("Search = %+v, %v", res, err)
	}
}

func TestSearXNGUnanswered(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"results":[],"unresponsive_engines":[["duckduckgo","CAPTCHA"]]}`)
	}))
	defer srv.Close()
	_, err := (&SearXNG{URL: srv.URL}).Search(t.Context(), "go context", 8)
	var u *ErrUnanswered
	if !errors.As(err, &u) || err.Error() != "the search engines didn't answer (duckduckgo: CAPTCHA)" {
		t.Errorf("Search: %v", err)
	}
}
