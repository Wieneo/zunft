package goproxy

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// hops answers each request with the response for its URL.
type hops map[string]*http.Response

func (h hops) RoundTrip(req *http.Request) (*http.Response, error) {
	if res, ok := h[req.URL.String()]; ok {
		return res, nil
	}
	return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
}

func redirect(to string) *http.Response {
	return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {to}}, Body: io.NopCloser(strings.NewReader(""))}
}

func TestFollowRedirects(t *testing.T) {
	ok := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("zip"))}
	get := func(rt http.RoundTripper, url string) (*http.Response, error) {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("User-Agent", "zunft-goproxy")
		return followRedirects{next: rt}.RoundTrip(req)
	}

	res, err := get(hops{
		"https://proxy.example/m/@v/v1.zip":         redirect("https://storage.example/m.zip?Signature=x"),
		"https://storage.example/m.zip?Signature=x": ok,
	}, "https://proxy.example/m/@v/v1.zip")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("followed: %v, %v", res, err)
	}

	if _, err := get(hops{"https://proxy.example/m/@v/v1.zip": redirect("http://storage.example/m.zip")}, "https://proxy.example/m/@v/v1.zip"); err == nil {
		t.Error("a redirect from HTTPS to HTTP must be refused")
	}
	if _, err := get(hops{"https://proxy.example/m/@v/v1.zip": redirect("file:///etc/passwd")}, "https://proxy.example/m/@v/v1.zip"); err == nil {
		t.Error("a redirect to another scheme must be refused")
	}
	if _, err := get(hops{"https://proxy.example/loop": redirect("/loop")}, "https://proxy.example/loop"); err == nil ||
		!strings.Contains(err.Error(), "too often") {
		t.Errorf("a redirect loop: %v", err)
	}
	// A relative address resolves against the upstream.
	res, err = get(hops{
		"https://proxy.example/m/@v/v1.zip": redirect("/blobs/m.zip"),
		"https://proxy.example/blobs/m.zip": ok,
	}, "https://proxy.example/m/@v/v1.zip")
	if err != nil || res.StatusCode != 200 {
		t.Errorf("relative redirect: %v, %v", res, err)
	}
}
