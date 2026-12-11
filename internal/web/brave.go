package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Brave searches the web with the Brave Search API: an official API with a key, one third party,
// no scraping that engines block.
type Brave struct {
	Key    string
	URL    string // default https://api.search.brave.com
	Client *Client
}

var tags = regexp.MustCompile(`<[^>]*>`)

func (b *Brave) Search(ctx context.Context, query string, limit int) ([]Result, error) {
	base := b.URL
	if base == "" {
		base = "https://api.search.brave.com"
	}
	u, err := url.Parse(strings.TrimRight(base, "/") + "/res/v1/web/search")
	if err != nil {
		return nil, err
	}
	u.RawQuery = url.Values{"q": {query}, "count": {strconv.Itoa(limit)}, "safesearch": {"off"}}.Encode()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := b.Client.GetWith(ctx, u, http.Header{"Accept": {"application/json"}, "X-Subscription-Token": {b.Key}})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Brave answered %s", res.Status)
	}
	var body struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := []Result{}
	for _, r := range body.Web.Results {
		if !strings.HasPrefix(r.URL, "https://") {
			continue
		}
		out = append(out, Result{Title: tags.ReplaceAllString(r.Title, ""), URL: r.URL, Snippet: clip(tags.ReplaceAllString(r.Description, ""), 300)})
		if len(out) == limit {
			break
		}
	}
	return out, nil
}
