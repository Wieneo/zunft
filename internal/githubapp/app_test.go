package githubapp_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/gitauth"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
)

// fake starts a fake GitHub with one repository the App is installed on, and the App for it.
func fake(t *testing.T) (*githubtest.Server, *githubapp.App) {
	t.Helper()
	gh, err := githubtest.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	gh.BaseURL = srv.URL + "/gh"
	srv.Config.Handler = http.StripPrefix("/gh", gh)
	if _, err := gh.AddRepo("example-org", "payments-api", map[string]string{"README.md": "hello\n"}); err != nil {
		t.Fatal(err)
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}
	return gh, app
}

func TestPublic(t *testing.T) {
	gh, enterprise := fake(t)
	if enterprise.Public() {
		t.Errorf("%s is taken for github.com", enterprise.Server())
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: "https://GitHub.com/"})
	if err != nil {
		t.Fatal(err)
	}
	if !app.Public() {
		t.Errorf("%s isn't taken for github.com", app.Server())
	}
}

func TestCovers(t *testing.T) {
	_, app := fake(t)
	server := app.Server()
	for remote, want := range map[string]string{
		server + "/example-org/payments-api.git": "example-org/payments-api",
		server + "/example-org/payments-api":     "example-org/payments-api",
		server + "/example-org":                  "",
		server + "/a/b/c.git":                    "",
		"https://gitlab.com/example-org/x.git":   "",
		"/local/path":                            "",
	} {
		r, ok := app.Covers(remote)
		if got := map[bool]string{true: r.String(), false: ""}[ok]; got != want {
			t.Errorf("Covers(%q) = %q, want %q", remote, got, want)
		}
	}
	gh, err := githubapp.New(githubapp.Config{AppID: 1, Key: mustKey(t), Server: "https://github.com"})
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := gh.Covers("https://github.com/golang/example.git"); !ok || r.String() != "golang/example" {
		t.Errorf("github.com: %v %v", r, ok)
	}
	if githubapp.APIURL("https://github.com") != "https://api.github.com/" || githubapp.APIURL("https://ghe.example.com/") != "https://ghe.example.com/api/v3/" {
		t.Error("APIURL")
	}
}

func mustKey(t *testing.T) []byte {
	gh, err := githubtest.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return gh.KeyPEM()
}

func TestTokensAndDraftPull(t *testing.T) {
	gh, app := fake(t)
	ctx := context.Background()
	repo := githubapp.Repo{Owner: "example-org", Name: "payments-api"}
	remote := gh.CloneURL("example-org", "payments-api")

	// Fetching gets a read-only token, cached.
	id := uuid.New()
	lookup := app.Lookup(func(context.Context, uuid.UUID) (string, error) { return remote, nil }, nil)
	cred, err := lookup(ctx, id)
	if err != nil || cred.Token == "" {
		t.Fatalf("lookup: %v %+v", err, cred)
	}
	if again, _ := lookup(ctx, id); again.Token != cred.Token {
		t.Error("the token isn't cached")
	}
	if toks := gh.Tokens(); len(toks) != 1 || toks[0].Write {
		t.Fatalf("tokens: %+v", toks)
	}

	// Pushing with the read-only token is refused; with the outbox's token it works.
	work := t.TempDir()
	run(t, "", "git", "-c", "http.extraHeader="+cred.Header(), "clone", "--quiet", remote, work)
	if err := os.WriteFile(filepath.Join(work, "fix.txt"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, work, "git", "-c", "user.name=Zunft", "-c", "user.email=z@example.com", "add", ".")
	run(t, work, "git", "-c", "user.name=Zunft", "-c", "user.email=z@example.com", "commit", "--quiet", "-m", "Fix")
	if out, err := gitOut(work, "-c", "http.extraHeader="+cred.Header(), "push", "--quiet", "origin", "HEAD:refs/heads/zunft/abc-fix"); err == nil {
		t.Fatalf("a read-only token pushed: %s", out)
	}
	wcred, err := app.PushCredential(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := gitOut(work, "-c", "http.extraHeader="+wcred.Header(), "push", "--quiet", "origin", "HEAD:refs/heads/zunft/abc-fix"); err != nil {
		t.Fatalf("push: %v: %s", err, out)
	}

	// A draft pull request, once: the second call finds it.
	if none, err := app.OpenFrom(ctx, repo, "zunft/abc-fix"); err != nil || none != nil {
		t.Fatalf("OpenFrom before a pull request: %+v, %v", none, err)
	}
	p, created, err := app.OpenDraft(ctx, repo, "zunft/abc-fix", "main", "Fix it", "Body")
	if err != nil || !created || p.Number != 1 || !p.Draft || p.URL == "" {
		t.Fatalf("OpenDraft: %v %v %+v", err, created, p)
	}
	again, created, err := app.OpenDraft(ctx, repo, "zunft/abc-fix", "main", "Fix it", "Body")
	if err != nil || created || again.Number != 1 {
		t.Fatalf("OpenDraft again: %v %v %+v", err, created, again)
	}
	if open, err := app.OpenFrom(ctx, repo, "zunft/abc-fix"); err != nil || open == nil || open.Number != 1 {
		t.Fatalf("OpenFrom: %+v, %v", open, err)
	}
	if _, err := app.Comment(ctx, repo, 1, "Pushed again"); err != nil {
		t.Fatal(err)
	}
	fp := gh.Pull("example-org", "payments-api", 1)
	if fp.User != githubtest.Bot || len(fp.Comments) != 1 || fp.HeadSHA == "" {
		t.Errorf("pull on the fake: %+v", fp)
	}
	// A comment Zunft posted is edited in place, not added to (D97, D133).
	if err := app.EditComment(ctx, repo, fp.Comments[0].ID, "Checks pass now."); err != nil {
		t.Fatal(err)
	}
	fp = gh.Pull("example-org", "payments-api", 1)
	if len(fp.Comments) != 1 || fp.Comments[0].Body != "Checks pass now." {
		t.Errorf("editing the comment: %+v", fp.Comments)
	}
}

// PullTemplate reads the repository's pull request template from GitHub's own list of places,
// in GitHub's order: the first that exists, or "" where the repository has none (the case's
// form then keeps Zunft's own body).
func TestPullTemplate(t *testing.T) {
	ctx := t.Context()
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"none", nil, ""},
		{"github folder", map[string]string{".github/pull_request_template.md": "One\n"}, "One\n"},
		{"github folder uppercase", map[string]string{".github/PULL_REQUEST_TEMPLATE.md": "Uppercase\n"}, "Uppercase\n"},
		{"first md in the folder", map[string]string{".github/PULL_REQUEST_TEMPLATE/first.md": "First\n", ".github/PULL_REQUEST_TEMPLATE/second.md": "Second\n"}, "First\n"},
		{"root lowercase", map[string]string{"pull_request_template.md": "Root\n"}, "Root\n"},
		{"root uppercase", map[string]string{"PULL_REQUEST_TEMPLATE.md": "Root upper\n"}, "Root upper\n"},
		{"docs", map[string]string{"docs/PULL_REQUEST_TEMPLATE.md": "Docs\n"}, "Docs\n"},
		{"precedence among files", map[string]string{".github/pull_request_template.md": "A\n", ".github/PULL_REQUEST_TEMPLATE.md": "B\n", "PULL_REQUEST_TEMPLATE.md": "C\n"}, "A\n"},
		{"precedence over the folder", map[string]string{".github/pull_request_template.md": "A\n", ".github/PULL_REQUEST_TEMPLATE/first.md": "F\n"}, "A\n"},
		{"empty folder falls on", map[string]string{".github/PULL_REQUEST_TEMPLATE/.gitkeep": "", "pull_request_template.md": "Root\n"}, "Root\n"},
		{"empty folder and none after", map[string]string{".github/PULL_REQUEST_TEMPLATE/.gitkeep": ""}, ""},
		{"no md in the folder", map[string]string{".github/PULL_REQUEST_TEMPLATE/readme.txt": "txt\n", "docs/PULL_REQUEST_TEMPLATE.md": "Docs\n"}, "Docs\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gh, app := fake(t)
			if len(tc.files) > 0 {
				if err := gh.SetPullTemplate("example-org", "payments-api", tc.files); err != nil {
					t.Fatal(err)
				}
			}
			got, err := app.PullTemplate(ctx, githubapp.Repo{Owner: "example-org", Name: "payments-api"})
			if err != nil || got != tc.want {
				t.Errorf("PullTemplate = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// The form a person opens a pull request with: GitHub's compare page, filled in (D124).
func TestNewPullURL(t *testing.T) {
	gh, app := fake(t)
	got := app.NewPullURL(githubapp.Repo{Owner: "example-org", Name: "payments-api"}, "zunft/7f3a-fix-rounding", "release/1.2", "Fix rounding & more", "Line one\n\n[task](https://zunft.example.com/x)")
	want := gh.BaseURL + "/example-org/payments-api/compare/release/1.2...zunft/7f3a-fix-rounding?" +
		"body=Line+one%0A%0A%5Btask%5D%28https%3A%2F%2Fzunft.example.com%2Fx%29&quick_pull=1&title=Fix+rounding+%26+more"
	if got != want {
		t.Errorf("NewPullURL:\n got %s\nwant %s", got, want)
	}

	// The fake has that page, for trying it in development: the form comes filled in.
	if _, err := gh.Commit("example-org", "payments-api", "zunft/7f3a-fix-rounding", "refs/heads/main", map[string]string{"fix.txt": "fixed\n"}, "Fix"); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(app.NewPullURL(githubapp.Repo{Owner: "example-org", Name: "payments-api"}, "zunft/7f3a-fix-rounding", "main", "Fix rounding & more", "Line one"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	page, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(page), `value="Fix rounding &amp; more"`) || !strings.Contains(string(page), ">Line one</textarea>") {
		t.Errorf("the fake's form: %d\n%s", res.StatusCode, page)
	}
}

// A commit's checks are its check runs and its commit statuses: the latest of each context, a
// pending one still running, and one that failed or errored failed (D126).
func TestChecksIncludeCommitStatuses(t *testing.T) {
	gh, app := fake(t)
	ctx := t.Context()
	r := githubapp.Repo{Owner: "example-org", Name: "payments-api"}
	sha, err := gh.Commit(r.Owner, r.Name, "lena/fix", "refs/heads/main", map[string]string{"fix.txt": "fixed\n"}, "Fix")
	if err != nil {
		t.Fatal(err)
	}
	if err := gh.FinishChecks(r.Owner, r.Name, sha, map[string]string{"test": ""}); err != nil {
		t.Fatal(err)
	}
	for _, st := range [][3]string{
		{"ci/unit", "pending", "Job started."}, {"ci/unit", "failure", "Job failed."},
		{"ci/e2e", "error", "The runner is gone."}, {"ci/lint", "success", ""}, {"merge-bot", "pending", "Needs a review."},
	} {
		if err := gh.SetStatus(r.Owner, r.Name, sha, st[0], st[1], st[2]); err != nil {
			t.Fatal(err)
		}
	}
	if err := gh.SetStatus(r.Owner, r.Name, strings.Repeat("0", 40), "ci/unit", "success", ""); err != nil {
		t.Fatal(err)
	}
	checks, err := app.Checks(ctx, r, sha)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range checks {
		kind := "run"
		if c.Reported {
			kind = "status"
		}
		got = append(got, fmt.Sprintf("%s %s %s %s failed=%t %q", kind, c.Name, c.Status, c.Conclusion, c.Failed(), c.Summary))
		if c.Reported && c.URL == "" {
			t.Errorf("%s has no address", c.Name)
		}
	}
	want := []string{
		`run test completed success failed=false ""`,
		`status ci/unit completed failure failed=true "Job failed."`,
		`status ci/e2e completed error failed=true "The runner is gone."`,
		`status ci/lint completed success failed=false ""`,
		`status merge-bot in_progress  failed=false "Needs a review."`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("checks:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}

	// The fake's page reports a status on a pull request's head, for trying it in development.
	if _, err := gh.OpenPull(r.Owner, r.Name, "lena/fix", "main", "Fix", "", "lena", false); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(gh.BaseURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(page), ">Status fails</button>") || !strings.Contains(string(page), ">Merge bot waits</button>") {
		t.Fatalf("the fake's page: %d\n%s", res.StatusCode, page)
	}
	res, err = http.PostForm(gh.BaseURL+"/_fake/status", url.Values{
		"repo": {r.Owner + "/" + r.Name}, "pull": {"1"}, "context": {"merge-bot"}, "state": {"success"}, "description": {"Ready to merge."},
	})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	checks, err = app.Checks(ctx, r, sha)
	if err != nil {
		t.Fatal(err)
	}
	if c := checks[len(checks)-1]; res.StatusCode != http.StatusOK || c.Name != "merge-bot" || c.Conclusion != "success" || c.Summary != "Ready to merge." {
		t.Errorf("after the page's form: %d, %+v", res.StatusCode, c)
	}
}

func TestNotInstalled(t *testing.T) {
	gh, app := fake(t)
	gh.Repo("example-org", "payments-api").Installed = false
	_, err := app.Token(context.Background(), githubapp.Repo{Owner: "example-org", Name: "payments-api"}, false)
	if !errors.Is(err, githubapp.ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
	// Fetching falls back to the other credentials.
	fallback := gitauth.Static(gitauth.Credential{Username: "u", Token: "source-token"})
	lookup := app.Lookup(func(context.Context, uuid.UUID) (string, error) {
		return gh.CloneURL("example-org", "payments-api"), nil
	}, fallback)
	if c, err := lookup(context.Background(), uuid.New()); err != nil || c.Token != "source-token" {
		t.Fatalf("fallback: %v %+v", err, c)
	}
	// Repositories elsewhere aren't the App's business.
	lookup = app.Lookup(func(context.Context, uuid.UUID) (string, error) { return "https://gitlab.com/a/b.git", nil }, fallback)
	if c, _ := lookup(context.Background(), uuid.New()); c.Token != "source-token" {
		t.Fatalf("elsewhere: %+v", c)
	}
}

func run(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestPatchLines(t *testing.T) {
	patch := "@@ -1,3 +1,4 @@\n package main\n-old\n+new\n+more\n context\n\\ No newline at end of file\n@@ -20,2 +21,2 @@ func x() {\n a\n+b"
	got := githubapp.PatchLines(patch)
	for _, n := range []int{1, 2, 3, 4, 21, 22} {
		if !got[n] {
			t.Errorf("line %d missing", n)
		}
	}
	if len(got) != 6 {
		t.Errorf("lines = %v", got)
	}
}

func TestLogTail(t *testing.T) {
	log := "2026-12-11T10:00:00.1234567Z first line\n2026-12-11T10:00:01Z \x1b[31msecond\x1b[0m line\n2026-12-11T10:00:02Z third line\n"
	if got := githubapp.LogTail(log, 1000); got != "first line\nsecond line\nthird line" {
		t.Errorf("whole log: %q", got)
	}
	if got := githubapp.LogTail(log, 18); got != "…\nthird line" {
		t.Errorf("tail: %q", got)
	}
}
