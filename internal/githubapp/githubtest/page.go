package githubtest

import (
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// The fake's own pages, to try Zunft's GitHub integration by hand: open a pull request as a
// person, also the one for a change Zunft pushed, finish its checks (check runs, or the commit
// statuses of a CI system outside GitHub), approve it.

var page = template.Must(template.New("page").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><title>Fake GitHub</title>
<style>
body{font:14px system-ui,sans-serif;max-width:60rem;margin:2rem auto;padding:0 1rem;color:#222}
h1{font-size:1.4rem}h2{font-size:1.1rem;margin-top:2rem}
.pull{border:1px solid #ddd;border-radius:8px;padding:.75rem 1rem;margin:.75rem 0}
.muted{color:#666}form{display:inline-block;margin:.25rem .5rem .25rem 0}
input,textarea{font:inherit}textarea{width:100%;height:4rem}
fieldset{border:1px solid #ddd;border-radius:8px;margin-top:1rem}
</style></head><body>
<h1>Fake GitHub</h1>
<p class="muted">The App is installed on every repository. Webhooks go to {{if .Webhook}}<code>{{.Webhook}}</code>{{else}}nowhere{{end}}.
Add <code>{{.BaseURL}}</code> as a GitHub source in Zunft, organisation <code>example-org</code>.</p>
{{range .Repos}}
<h2>{{.Owner}}/{{.Name}}</h2>
<p class="muted">Clone: <code>{{$.BaseURL}}/{{.Owner}}/{{.Name}}.git</code></p>
{{$repo := .}}
{{range .Pulls}}
<div class="pull">
<b>#{{.Number}} {{.Title}}</b> <span class="muted">{{.Head}} → {{.Base}} by {{.User}}, {{if .Merged}}merged{{else}}{{.State}}{{end}}{{if .Draft}}, draft{{end}}, at {{printf "%.8s" .HeadSHA}}</span>
{{range .Reviews}}<div class="muted">Review by {{.User}}: {{.State}}{{if .Body}}: {{.Body}}{{end}}{{range .Comments}}<br>&nbsp;&nbsp;{{.Path}}:{{.Line}}: {{.Body}}{{end}}</div>{{end}}
{{range .Comments}}<div class="muted">Comment by {{.User}}: {{.Body}}</div>{{end}}
<div>
<form method="post" action="{{$.Prefix}}/_fake/checks"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="log" value=""><button>Checks pass</button></form>
<form method="post" action="{{$.Prefix}}/_fake/checks"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="log" value="--- FAIL: TestAmount (0.00s)
    amount_test.go:12: got 9.99, want 10.00
FAIL
exit status 1"><button>Checks fail</button></form>
<form method="post" action="{{$.Prefix}}/_fake/status"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="context" value="ci/unit-tests"><input type="hidden" name="state" value="success"><input type="hidden" name="description" value="Job succeeded."><button>Status passes</button></form>
<form method="post" action="{{$.Prefix}}/_fake/status"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="context" value="ci/unit-tests"><input type="hidden" name="state" value="failure"><input type="hidden" name="description" value="Job failed."><button>Status fails</button></form>
<form method="post" action="{{$.Prefix}}/_fake/status"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="context" value="merge-bot"><input type="hidden" name="state" value="pending"><input type="hidden" name="description" value="Needs a review."><button>Merge bot waits</button></form>
<form method="post" action="{{$.Prefix}}/_fake/status"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="context" value="merge-bot"><input type="hidden" name="state" value="success"><input type="hidden" name="description" value="Ready to merge."><button>Merge bot is content</button></form>
<form method="post" action="{{$.Prefix}}/_fake/review"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="state" value="APPROVED"><button>Approve as lena</button></form>
<form method="post" action="{{$.Prefix}}/_fake/dismiss"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><button>Dismiss approvals</button></form>
{{if .Draft}}<form method="post" action="{{$.Prefix}}/_fake/pull"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="action" value="ready_for_review"><button>Ready for review</button></form>{{end}}
{{if eq .State "open"}}<form method="post" action="{{$.Prefix}}/_fake/pull"><input type="hidden" name="repo" value="{{$repo.Owner}}/{{$repo.Name}}"><input type="hidden" name="pull" value="{{.Number}}"><input type="hidden" name="action" value="merged"><button>Merge</button></form>{{end}}
</div>
</div>
{{else}}<p class="muted">No pull requests.</p>{{end}}
<fieldset><legend>Open a pull request as a person</legend>
<form method="post" action="{{$.Prefix}}/_fake/open" style="display:block">
<input type="hidden" name="repo" value="{{.Owner}}/{{.Name}}">
<p><input name="title" placeholder="Title" required size="40"> <input name="branch" placeholder="Branch, e.g. lena/fix-rounding" required size="25"></p>
<p><input name="path" placeholder="File, e.g. amount.go" required size="40"></p>
<p><textarea name="content" placeholder="The file's new content" required></textarea></p>
<button>Commit and open</button>
</form></fieldset>
{{end}}
</body></html>`))

// GitHub's compare page with its form open, as the address Zunft gives a person for opening a
// change's pull request leads to it (D124): the title and the body come filled in.
var compare = template.Must(template.New("compare").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><title>Open a pull request · Fake GitHub</title>
<style>
body{font:14px system-ui,sans-serif;max-width:60rem;margin:2rem auto;padding:0 1rem;color:#222}
h1{font-size:1.4rem}.muted{color:#666}input,textarea{font:inherit;width:100%;box-sizing:border-box}
textarea{height:16rem}
</style></head><body>
<h1>Open a pull request</h1>
<p class="muted">{{.Repo}}: <code>{{.Head}}</code> into <code>{{.Base}}</code>, as lena.</p>
<form method="post" action="{{.Prefix}}/_fake/compare">
<input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="head" value="{{.Head}}"><input type="hidden" name="base" value="{{.Base}}">
<p><input name="title" value="{{.Title}}" required></p>
<p><textarea name="body">{{.Body}}</textarea></p>
<button>Create pull request</button>
</form>
</body></html>`))

func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	base, head, ok := strings.Cut(r.PathValue("branches"), "...")
	repo := s.Repo(r.PathValue("owner"), r.PathValue("repo"))
	if !ok || repo == nil || s.head(repo.Owner, repo.Name, head) == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = compare.Execute(w, map[string]any{
		"Repo": repo.Owner + "/" + repo.Name, "Base": base, "Head": head, "Prefix": s.prefix(),
		"Title": r.URL.Query().Get("title"), "Body": r.URL.Query().Get("body"),
	})
}

// prefix is the path the fake is served under.
func (s *Server) prefix() string {
	if i := strings.Index(s.BaseURL, "://"); i >= 0 {
		if j := strings.Index(s.BaseURL[i+3:], "/"); j >= 0 {
			return s.BaseURL[i+3+j:]
		}
	}
	return ""
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	repos := make([]*Repo, 0, len(s.repos))
	for _, repo := range s.repos {
		repos = append(repos, repo)
	}
	s.mu.Unlock()
	slices.SortFunc(repos, func(a, b *Repo) int { return strings.Compare(a.Owner+"/"+a.Name, b.Owner+"/"+b.Name) })
	prefix := s.prefix()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = page.Execute(w, map[string]any{"Repos": repos, "BaseURL": s.BaseURL, "Prefix": prefix, "Webhook": s.Webhook})
}

// act carries out a form of the page.
func (s *Server) act(w http.ResponseWriter, r *http.Request) {
	owner, name, _ := strings.Cut(r.FormValue("repo"), "/")
	number, _ := strconv.Atoi(r.FormValue("pull"))
	var err error
	switch r.PathValue("action") {
	case "open":
		branch := strings.TrimSpace(r.FormValue("branch"))
		if _, err = s.Commit(owner, name, branch, "refs/heads/main", map[string]string{r.FormValue("path"): r.FormValue("content")}, r.FormValue("title")); err == nil {
			_, err = s.OpenPull(owner, name, branch, "main", r.FormValue("title"), "", "lena", false)
		}
	case "compare":
		_, err = s.OpenPull(owner, name, r.FormValue("head"), r.FormValue("base"), r.FormValue("title"), r.FormValue("body"), "lena", false)
	case "checks":
		p := s.Pull(owner, name, number)
		if p == nil {
			http.NotFound(w, r)
			return
		}
		err = s.FinishChecks(owner, name, p.HeadSHA, map[string]string{"test": r.FormValue("log")})
	case "status":
		// A commit status, as a CI system outside GitHub reports it (D126).
		p := s.Pull(owner, name, number)
		if p == nil {
			http.NotFound(w, r)
			return
		}
		err = s.SetStatus(owner, name, p.HeadSHA, r.FormValue("context"), r.FormValue("state"), r.FormValue("description"))
	case "review":
		err = s.Review(owner, name, number, "lena", r.FormValue("state"), "")
	case "dismiss":
		err = s.Dismiss(owner, name, number)
	case "pull":
		err = s.SetPull(owner, name, number, r.FormValue("action"))
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, s.BaseURL+"/", http.StatusSeeOther)
}

// Sample adds the repository the fake starts with in development: a small Go service with a
// test.
func (s *Server) Sample() error {
	_, err := s.AddRepo("example-org", "payments-api", map[string]string{
		"go.mod":    "module example.com/payments-api\n\ngo 1.24\n",
		"README.md": "# payments-api\n\nTakes payments and refunds them. Amounts are in cents.\n",
		"amount.go": `package main

import "fmt"

// Format shows an amount in cents as euros.
func Format(cents int64) string {
	return fmt.Sprintf("%d.%02d EUR", cents/100, cents%100)
}

func main() {
	fmt.Println(Format(1000))
}
`,
		"amount_test.go": `package main

import "testing"

func TestFormat(t *testing.T) {
	if got := Format(1000); got != "10.00 EUR" {
		t.Fatalf("got %q", got)
	}
}
`,
		".github/workflows/ci.yml": "name: CI\non: [pull_request]\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v5\n      - uses: actions/setup-go@v6\n      - run: go test ./...\n",
	})
	return err
}
