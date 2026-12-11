// Package web makes the agents' web requests (D66): searches on SearXNG and Sourcegraph, and
// fetching one page as text. Everything goes out over HTTPS, to public addresses only, never
// to a model provider; in a cluster through an egress proxy that enforces the same.
package web

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// DefaultDeniedHosts are model providers' API hosts: nothing goes there (egress.md). An entry
// starting with "." matches the domain's subdomains.
var DefaultDeniedHosts = []string{
	"api.openai.com", "chatgpt.com", "chat.openai.com", ".openai.azure.com", "api.anthropic.com", "claude.ai",
	"generativelanguage.googleapis.com", "aiplatform.googleapis.com", "gemini.google.com",
	"api.mistral.ai", "api.cohere.com", "api.cohere.ai", "api.groq.com", "api.together.xyz", "api.together.ai",
	"openrouter.ai", "api.deepseek.com", "api.x.ai", "api.perplexity.ai", "api.fireworks.ai",
	"api-inference.huggingface.co", "router.huggingface.co", ".bedrock-runtime.amazonaws.com",
}

// ClientConfig configures the outbound client.
type ClientConfig struct {
	// Proxy is the egress proxy, e.g. http://smokescreen:4750. Empty: Zunft connects itself, to
	// public addresses only.
	Proxy string
	// DeniedHosts are never contacted; DefaultDeniedHosts if nil.
	DeniedHosts []string
	// AllowPrivate and TLS let tests reach a local server. Never in production.
	AllowPrivate bool
	TLS          *tls.Config
	Timeout      time.Duration
}

// ErrDenied is a request Zunft refuses to make.
var ErrDenied = errors.New("refused")

// Client is the outbound HTTP client.
type Client struct {
	*http.Client
	denied []string
	// Tests reach plain-http servers on loopback.
	allowHTTP bool
}

func NewClient(cfg ClientConfig) (*Client, error) {
	denied := cfg.DeniedHosts
	if denied == nil {
		denied = DefaultDeniedHosts
	}
	c := &Client{denied: denied}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		TLSClientConfig:       cfg.TLS,
	}
	if cfg.Proxy != "" {
		u, err := url.Parse(cfg.Proxy)
		if err != nil {
			return nil, fmt.Errorf("egress proxy: %w", err)
		}
		transport.Proxy = http.ProxyURL(u)
	} else if !cfg.AllowPrivate {
		// Checked on the address actually connected to, so DNS can't point a public name at an
		// internal address between the check and the connection.
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			if !Public(ip) {
				return fmt.Errorf("%w: %s is not a public address", ErrDenied, ip)
			}
			return nil
		}
	}
	transport.DialContext = dialer.DialContext
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	c.Client = &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return c.Allowed(req.URL, cfg.AllowPrivate)
		},
	}
	c.allowHTTP = cfg.AllowPrivate
	return c, nil
}

// Allowed checks an address before any request: HTTPS, no credentials, not a denied host.
func (c *Client) Allowed(u *url.URL, allowHTTP bool) error {
	switch {
	case u.Scheme != "https" && !(allowHTTP && u.Scheme == "http"):
		return fmt.Errorf("%w: only https addresses", ErrDenied)
	case u.User != nil:
		return fmt.Errorf("%w: addresses with credentials", ErrDenied)
	case u.Hostname() == "":
		return fmt.Errorf("%w: no host", ErrDenied)
	}
	host := strings.ToLower(u.Hostname())
	for _, d := range c.denied {
		if host == d || (strings.HasPrefix(d, ".") && strings.HasSuffix(host, d)) {
			return fmt.Errorf("%w: %s is a model provider", ErrDenied, host)
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil && !Public(ip) && !allowHTTP {
		return fmt.Errorf("%w: %s is not a public address", ErrDenied, ip)
	}
	return nil
}

// Get fetches an address after checking it.
func (c *Client) Get(ctx context.Context, u *url.URL, accept string) (*http.Response, error) {
	return c.GetWith(ctx, u, http.Header{"Accept": {accept}})
}

// GetWith fetches an address after checking it, with extra headers such as an API key.
func (c *Client) GetWith(ctx context.Context, u *url.URL, header http.Header) (*http.Response, error) {
	if err := c.Allowed(u, c.allowHTTP); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		for _, v := range vs {
			if v != "" {
				req.Header.Add(k, v)
			}
		}
	}
	req.Header.Set("User-Agent", "Zunft web tools")
	return c.Do(req)
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
}

// Public reports whether an address is on the public internet.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
