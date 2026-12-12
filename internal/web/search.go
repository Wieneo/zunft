package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Result is one web search hit.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// ErrUnanswered: the search engines behind SearXNG didn't answer, e.g. with a CAPTCHA. That's
// different from finding nothing.
type ErrUnanswered struct{ Engines []string }

func (e *ErrUnanswered) Error() string {
	return "the search engines didn't answer (" + strings.Join(e.Engines, ", ") + ")"
}

// Searcher is a web search backend.
type Searcher interface {
	Search(ctx context.Context, query string, limit int) ([]Result, error)
}

// SearXNG searches the web through a SearXNG instance in our own network, which asks the
// search engines it's configured with.
type SearXNG struct {
	URL    string
	Client *http.Client
}

func (s *SearXNG) Search(ctx context.Context, query string, limit int) ([]Result, error) {
	u, err := url.Parse(strings.TrimRight(s.URL, "/") + "/search")
	if err != nil {
		return nil, err
	}
	// "it" adds the engines for code and technical questions, e.g. GitHub and Stack Overflow.
	u.RawQuery = url.Values{"q": {query}, "format": {"json"}, "language": {"en"}, "safesearch": {"0"}, "categories": {"general,it"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SearXNG answered %s", res.Status)
	}
	var body struct {
		Results []struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"results"`
		Unresponsive [][]string `json:"unresponsive_engines"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return nil, err
	}
	if len(body.Results) == 0 && len(body.Unresponsive) > 0 {
		e := &ErrUnanswered{}
		for _, u := range body.Unresponsive {
			e.Engines = append(e.Engines, strings.Join(u, ": "))
		}
		return nil, e
	}
	out := []Result{}
	for _, r := range body.Results {
		if !strings.HasPrefix(r.URL, "https://") {
			continue
		}
		out = append(out, Result{Title: r.Title, URL: r.URL, Snippet: clip(r.Content, 300)})
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// CodeResult is one hit in public code.
type CodeResult struct {
	Repo    string `json:"repo"`
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Preview string `json:"preview,omitempty"`
	// URL is the file as plain text, for fetch_page.
	URL string `json:"url"`
}

// Sourcegraph searches public code on sourcegraph.com (or another instance).
type Sourcegraph struct {
	URL    string
	Client *Client
	// Timeout bounds one search. Broad queries stream for a long time, so this is longer than a
	// page fetch. Zero: 60s.
	Timeout time.Duration
}

func (s *Sourcegraph) Search(ctx context.Context, query string, limit int) ([]CodeResult, error) {
	base, err := url.Parse(strings.TrimRight(s.URL, "/"))
	if err != nil {
		return nil, err
	}
	if !strings.Contains(query, "count:") {
		query += fmt.Sprintf(" count:%d", limit*2)
	}
	u := *base
	u.Path += "/.api/search/stream"
	u.RawQuery = url.Values{"q": {query}}.Encode()
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := s.Client.Get(ctx, &u, "text/event-stream")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Sourcegraph answered %s", res.Status)
	}
	out := []CodeResult{}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
			if event == "done" {
				return out, nil
			}
		case strings.HasPrefix(line, "data: ") && event == "matches":
			var matches []sgMatch
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &matches); err != nil {
				continue
			}
			for _, m := range matches {
				if m.Type != "content" && m.Type != "path" && m.Type != "symbol" {
					continue
				}
				r := CodeResult{Repo: m.Repository, Path: m.Path, URL: rawURL(base, m)}
				switch {
				case len(m.ChunkMatches) > 0:
					r.Line = m.ChunkMatches[0].ContentStart.Line + 1
					r.Preview = clip(strings.TrimSpace(m.ChunkMatches[0].Content), 400)
				case len(m.LineMatches) > 0:
					r.Line = m.LineMatches[0].LineNumber + 1
					r.Preview = clip(strings.TrimSpace(m.LineMatches[0].Line), 400)
				}
				out = append(out, r)
				if len(out) == limit {
					return out, nil
				}
			}
		}
	}
	// The stream ended without "done". When the search's time ran out, the read can end without
	// an error of its own: that is still the timeout.
	if err := ctx.Err(); err != nil {
		return out, err
	}
	return out, sc.Err()
}

type sgMatch struct {
	Type         string `json:"type"`
	Repository   string `json:"repository"`
	Path         string `json:"path"`
	Commit       string `json:"commit"`
	ChunkMatches []struct {
		Content      string `json:"content"`
		ContentStart struct {
			Line int `json:"line"`
		} `json:"contentStart"`
	} `json:"chunkMatches"`
	LineMatches []struct {
		Line       string `json:"line"`
		LineNumber int    `json:"lineNumber"`
	} `json:"lineMatches"`
}

// rawURL is the file as plain text: from GitHub directly, else from Sourcegraph.
func rawURL(base *url.URL, m sgMatch) string {
	rev := m.Commit
	if rev == "" {
		rev = "HEAD"
	}
	if repo, ok := strings.CutPrefix(m.Repository, "github.com/"); ok {
		return "https://raw.githubusercontent.com/" + repo + "/" + rev + "/" + escapePath(m.Path)
	}
	return base.String() + "/" + m.Repository + "@" + rev + "/-/raw/" + escapePath(m.Path)
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
