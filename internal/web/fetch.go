package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	readability "codeberg.org/readeck/go-readability/v2"
	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
)

// MaxPage is the most of a page Zunft reads.
const MaxPage = 4 << 20

// Page is a fetched page as text.
type Page struct {
	URL   string // after redirects
	Title string
	Text  string // Markdown for HTML pages, else the text as it came
	// Links on the page to the same host, absolute.
	Links []string
}

// Fetch loads one page and turns it into text: the main content of an HTML page as Markdown,
// text formats as they are. Other content types are refused.
func (c *Client) Fetch(ctx context.Context, u *url.URL) (Page, error) {
	res, err := c.Get(ctx, u, "text/html, text/plain, text/markdown, application/json, application/yaml;q=0.9, */*;q=0.1")
	if err != nil {
		return Page{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Page{}, fmt.Errorf("the server answered %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxPage))
	if err != nil {
		return Page{}, err
	}
	final := res.Request.URL
	page := Page{URL: final.String()}
	ct, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	switch {
	case ct == "text/html" || ct == "application/xhtml+xml":
		return htmlPage(page, final, body)
	case strings.HasPrefix(ct, "text/") || ct == "application/json" || strings.HasSuffix(ct, "+json") ||
		ct == "application/yaml" || ct == "application/x-yaml" || ct == "application/xml" || ct == "":
		page.Text = string(bytes.ToValidUTF8(body, []byte("�")))
		return page, nil
	}
	return Page{}, fmt.Errorf("%s isn't text", ct)
}

func htmlPage(page Page, base *url.URL, body []byte) (Page, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return page, errors.New("the page isn't readable HTML")
	}
	page.Links = sameHostLinks(doc, base)
	domain := base.Scheme + "://" + base.Host
	// The main content, without navigation and footers, when readability finds it.
	if a, err := readability.FromReader(bytes.NewReader(body), base); err == nil && a.Node != nil {
		absolute(a.Node, base)
		if md, err := htmltomarkdown.ConvertNode(a.Node, converter.WithDomain(domain)); err == nil && len(bytes.TrimSpace(md)) > 200 {
			page.Title, page.Text = a.Title(), string(md)
			return page, nil
		}
	}
	absolute(doc, base)
	md, err := htmltomarkdown.ConvertNode(doc, converter.WithDomain(domain))
	if err != nil {
		return page, errors.New("the page couldn't be turned into text")
	}
	page.Title, page.Text = title(doc), string(md)
	return page, nil
}

// absolute resolves links and images against the page's address, so "#Context" on
// pkg.go.dev/context stays on that page.
func absolute(n *html.Node, base *url.URL) {
	if n.Type == html.ElementNode {
		for i, a := range n.Attr {
			if (a.Key == "href" && n.Data == "a") || (a.Key == "src" && n.Data == "img") {
				if u, err := base.Parse(strings.TrimSpace(a.Val)); err == nil {
					n.Attr[i].Val = u.String()
				}
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		absolute(c, base)
	}
}

// sameHostLinks returns the page's links to its own host, absolute and without fragments.
func sameHostLinks(doc *html.Node, base *url.URL) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if a.Key != "href" {
					continue
				}
				u, err := base.Parse(strings.TrimSpace(a.Val))
				if err != nil || u.Host != base.Host || (u.Scheme != "https" && u.Scheme != base.Scheme) {
					continue
				}
				u.Fragment = ""
				if s := u.String(); !seen[s] && len(out) < 300 {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

func title(doc *html.Node) string {
	var t string
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "title" && n.FirstChild != nil {
			t = strings.TrimSpace(n.FirstChild.Data)
			return true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(doc)
	return t
}
