package outbox_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
	"zunft/internal/outbox"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

// setupGitHub is setup with the repository on a fake GitHub that has the App installed.
func setupGitHub(t *testing.T) (*env, *githubtest.Server) {
	gh, err := githubtest.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.StripPrefix("/gh", gh))
	t.Cleanup(srv.Close)
	gh.BaseURL = srv.URL + "/gh"
	if _, err := gh.AddRepo("example-org", "stats", map[string]string{"stats.go": "package stats\n"}); err != nil {
		t.Fatal(err)
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}

	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	q := &queue{}
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour, MaxChangeSetBytes: 1 << 20}}, q, slog.Default())
	remote := gh.CloneURL("example-org", "stats")
	repo, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "example-org/stats", Remote: remote})
	if err != nil {
		t.Fatal(err)
	}
	wi, err := svc.Engineer.CreateWorkItem(t.Context(), u, engineer.WorkItemInput{RepoID: repo.ID, Title: "Add Median", Description: "Median of a slice, for the report."})
	if err != nil {
		t.Fatal(err)
	}
	ob := outbox.New(pool, svc, q, &outbox.GitPusher{Cache: repocache.New(t.TempDir(), nil, time.Minute), GitHub: app}, slog.Default())
	ob.WithGitHub(app, "https://zunft.example.com", true)
	return &env{pool: pool, svc: svc, outbox: ob, queue: q, user: u, remote: remote, wi: wi, app: app}, gh
}

// Where the App opens the pull requests: after the ack, the outbox pushes with the App's token
// that can write and opens a draft pull request naming the engineer (D34); a newer change of the
// same ticket updates it.
func TestPushOpensDraftPullRequest(t *testing.T) {
	e, gh := setupGitHub(t)
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	if it.Status != enum.OutboxDone || !strings.Contains(it.Result, "Opened draft pull request #1") {
		t.Fatalf("after the push: %+v", it)
	}
	p := gh.Pull("example-org", "stats", 1)
	if p == nil || !p.Draft || p.User != githubtest.Bot || p.Head != cs.Branch || p.Base != "main" || p.HeadSHA != cs.HeadSHA || p.Title != "Add Median" {
		t.Fatalf("pull request: %+v", p)
	}
	for _, want := range []string{"Median of a slice", "Added median.go", "Lena Hoffmann approved pushing it", "https://zunft.example.com/work/tasks/" + e.wi.ID.String()} {
		if !strings.Contains(p.Body, want) {
			t.Errorf("the body lacks %q:\n%s", want, p.Body)
		}
	}
	var write int
	for _, tok := range gh.Tokens() {
		if tok.Write {
			write++
		}
	}
	if write != 1 {
		t.Errorf("tokens that can write: %d, want 1 (the outbox's)", write)
	}
	wi, err := e.svc.Engineer.WorkItem(ctx, e.wi.ID)
	if err != nil || wi.PullRequest == nil || wi.PullRequest.Number != 1 || wi.PullRequest.State != enum.PullOpen || !wi.PullRequest.Draft || wi.PullRequest.HeadSHA != cs.HeadSHA {
		t.Fatalf("the ticket's pull request: %+v, %v", wi.PullRequest, err)
	}

	// The ticket's next change replaces the branch; the pull request hears about it.
	cs2 := e.changeSet(t, "mean.go")
	it2, err := e.outbox.ProposeChangeSet(ctx, cs2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it2.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it2.ID, true); err != nil {
		t.Fatal(err)
	}
	it2, _ = e.outbox.Get(ctx, it2.ID)
	if it2.Status != enum.OutboxDone || !strings.Contains(it2.Result, "Updated pull request #1") {
		t.Fatalf("second push: %+v", it2)
	}
	p = gh.Pull("example-org", "stats", 1)
	if len(gh.Pulls("example-org", "stats")) != 1 || p.HeadSHA != cs2.HeadSHA || len(p.Comments) != 1 || !strings.Contains(p.Comments[0].Body, "Lena Hoffmann approved it") {
		t.Fatalf("after the second push: %+v", p)
	}
}

// Where a person opens the pull requests (D124), the outbox pushes the branch with the App's
// token and opens nothing: the item says where to open it, GitHub's form filled in with the task
// and what the Engineer did. Once someone opened it, the task's next change is told to that pull
// request like to any of Zunft's own.
func TestPushLeavesPullRequestToPerson(t *testing.T) {
	e, gh := setupGitHub(t)
	e.outbox.WithGitHub(e.app, "https://zunft.example.com", false)
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	if it.Status != enum.OutboxDone || !strings.Contains(it.Result, "Pushed "+cs.Branch) || !strings.Contains(it.Result, "waits for a person to open the pull request") {
		t.Fatalf("after the push: %+v", it)
	}
	if n := len(gh.Pulls("example-org", "stats")); n != 0 {
		t.Fatalf("Zunft opened %d pull requests itself", n)
	}
	form, err := url.Parse(it.OpenPullURL)
	if err != nil || !strings.HasPrefix(it.OpenPullURL, gh.BaseURL+"/example-org/stats/compare/main..."+cs.Branch+"?") {
		t.Fatalf("where to open it: %q, %v", it.OpenPullURL, err)
	}
	q := form.Query()
	if q.Get("quick_pull") != "1" || q.Get("title") != "Add Median" {
		t.Errorf("the form: %v", q)
	}
	for _, want := range []string{"Median of a slice", "Added median.go", "Lena Hoffmann approved pushing it", "https://zunft.example.com/work/tasks/" + e.wi.ID.String()} {
		if !strings.Contains(q.Get("body"), want) {
			t.Errorf("the form's body lacks %q:\n%s", want, q.Get("body"))
		}
	}
	if wi, err := e.svc.Engineer.WorkItem(ctx, e.wi.ID); err != nil || wi.PullRequest != nil {
		t.Fatalf("the ticket has a pull request nobody opened: %+v, %v", wi.PullRequest, err)
	}

	// Lena opens it; the ticket's next change replaces the branch, and her pull request hears of it.
	if _, err := gh.OpenPull("example-org", "stats", cs.Branch, "main", q.Get("title"), q.Get("body"), "lena", false); err != nil {
		t.Fatal(err)
	}
	cs2 := e.changeSet(t, "mean.go")
	it2, err := e.outbox.ProposeChangeSet(ctx, cs2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it2.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it2.ID, true); err != nil {
		t.Fatal(err)
	}
	it2, _ = e.outbox.Get(ctx, it2.ID)
	if it2.Status != enum.OutboxDone || !strings.Contains(it2.Result, "Updated pull request #1") || it2.OpenPullURL != "" {
		t.Fatalf("second push: %+v", it2)
	}
	p := gh.Pull("example-org", "stats", 1)
	if len(gh.Pulls("example-org", "stats")) != 1 || p.User != "lena" || p.HeadSHA != cs2.HeadSHA || len(p.Comments) != 1 || !strings.Contains(p.Comments[0].Body, "Lena Hoffmann approved it") {
		t.Fatalf("after the second push: %+v", p)
	}
	wi, err := e.svc.Engineer.WorkItem(ctx, e.wi.ID)
	if err != nil || wi.PullRequest == nil || wi.PullRequest.Number != 1 || wi.PullRequest.Author != "lena" {
		t.Fatalf("the ticket's pull request: %+v, %v", wi.PullRequest, err)
	}
}

// A long task and a long summary are cut until GitHub takes the form's address; the line that
// says where the change comes from stays.
func TestPullFormFitsAnAddress(t *testing.T) {
	e, _ := setupGitHub(t)
	e.outbox.WithGitHub(e.app, "https://zunft.example.com", false)
	ctx := t.Context()
	if _, err := e.pool.Exec(ctx, `UPDATE work_items SET description = $2 WHERE id = $1`, e.wi.ID, strings.Repeat("Ünïcödé needs three bytes each in an address.\n", 200)); err != nil {
		t.Fatal(err)
	}
	cs := e.changeSet(t, "median.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	form, err := url.Parse(it.OpenPullURL)
	if err != nil || it.OpenPullURL == "" || len(it.OpenPullURL) > githubapp.MaxPullURL {
		t.Fatalf("the form's address is %d bytes: %v", len(it.OpenPullURL), err)
	}
	if body := form.Query().Get("body"); !strings.Contains(body, "Ünïcödé") || !strings.Contains(body, "Lena Hoffmann approved pushing it") {
		t.Errorf("the body: %s", body)
	}
}

// pullTemplate is a repository template with a section for the task, one for the Engineer's
// work and one for the tests, where Zunft checks the tests checkbox but not documentation.
const pullTemplate = "## Summary\n\n## What the Engineer did\n\n## Tests\n\n- [ ] Tests run in Zunft's sandbox\n- [ ] Documentation updated\n"

// setPullTemplateToTest commits the template on the repository's default branch and gives the
// change a test result, so the body has evidence to check a checkbox with.
func setPullTemplateToTest(t *testing.T, e *env, gh *githubtest.Server, cs engineer.ChangeSet) {
	t.Helper()
	if err := gh.SetPullTemplate("example-org", "stats", map[string]string{".github/pull_request_template.md": pullTemplate}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE change_sets SET test_command = $2, test_exit = 0 WHERE id = $1`, cs.ID, "go test ./..."); err != nil {
		t.Fatal(err)
	}
}

// A draft the App opens honors the repository's pull request template: its headings stay, the
// task goes under Summary, the Engineer's work under its heading, the tests under Tests, and
// the evidence checks the tests checkbox but not the documentation one.
func TestDraftUnderTemplate(t *testing.T) {
	e, gh := setupGitHub(t)
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	setPullTemplateToTest(t, e, gh, cs)
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	p := gh.Pull("example-org", "stats", 1)
	if p == nil || !p.Draft || p.User != githubtest.Bot {
		t.Fatalf("the draft: %+v", p)
	}
	for _, want := range []string{
		"## Summary\n\nMedian of a slice, for the report.",
		"## What the Engineer did\n\nAdded median.go",
		"## Tests\n\nTests: `go test ./...` exited with 0 in Zunft's sandbox.",
		"- [x] Tests run in Zunft's sandbox",
		"- [ ] Documentation updated",
		"[Add Median](https://zunft.example.com/work/tasks/" + e.wi.ID.String() + ")",
	} {
		if !strings.Contains(p.Body, want) {
			t.Errorf("the draft's body lacks %q:\n%s", want, p.Body)
		}
	}
}

// The form a person opens carries the template too, within what an address holds.
func TestFormUnderTemplate(t *testing.T) {
	e, gh := setupGitHub(t)
	e.outbox.WithGitHub(e.app, "https://zunft.example.com", false)
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	setPullTemplateToTest(t, e, gh, cs)
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	form, err := url.Parse(it.OpenPullURL)
	if err != nil || it.OpenPullURL == "" || len(it.OpenPullURL) > githubapp.MaxPullURL {
		t.Fatalf("the form's address is %d bytes: %v", len(it.OpenPullURL), err)
	}
	body := form.Query().Get("body")
	for _, want := range []string{
		"## Summary\n\nMedian of a slice, for the report.",
		"## What the Engineer did\n\nAdded median.go",
		"- [x] Tests run in Zunft's sandbox",
		"- [ ] Documentation updated",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form's body lacks %q:\n%s", want, body)
		}
	}
}

// A change whose Engineer drafted its pull request from the repository's template carries that
// draft: the draft the App opens shows the draft's title and body as the Engineer proposed them,
// no template assembly, with the attribution still the last line.
func TestDraftCarriesTheEngineersDraft(t *testing.T) {
	e, gh := setupGitHub(t)
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	draft := "## Summary\n\nMedian of a slice, with tests."
	if _, err := e.pool.Exec(ctx, `UPDATE change_sets SET pr_title = $2, pr_body = $3 WHERE id = $1`, cs.ID, "stats: add Median", draft); err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	p := gh.Pull("example-org", "stats", 1)
	if p == nil || p.Title != "stats: add Median" || !strings.HasPrefix(p.Body, draft+"\n\n") ||
		!strings.HasSuffix(p.Body, "Each approved change of the task replaces this branch.") {
		t.Fatalf("the draft's title and body: %+v\n---\n%s", p, p.Body)
	}
	if strings.Contains(p.Body, "What Zunft's Engineer did") {
		t.Errorf("the draft's body must not hold the fallback's own assembly:\n%s", p.Body)
	}
}

// The form a person opens carries the same draft, within what an address holds.
func TestFormCarriesTheEngineersDraft(t *testing.T) {
	e, _ := setupGitHub(t)
	e.outbox.WithGitHub(e.app, "https://zunft.example.com", false)
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	draft := "## Summary\n\nMedian of a slice, with tests."
	if _, err := e.pool.Exec(ctx, `UPDATE change_sets SET pr_title = $2, pr_body = $3 WHERE id = $1`, cs.ID, "stats: add Median", draft); err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	form, err := url.Parse(it.OpenPullURL)
	if err != nil || it.OpenPullURL == "" || len(it.OpenPullURL) > githubapp.MaxPullURL {
		t.Fatalf("the form's address is %d bytes: %v", len(it.OpenPullURL), err)
	}
	if title := form.Query().Get("title"); title != "stats: add Median" {
		t.Errorf("the form's title: %q", title)
	}
	if body := form.Query().Get("body"); !strings.Contains(body, draft) || !strings.Contains(body, "Lena Hoffmann approved pushing it") {
		t.Errorf("the form's body: %s", body)
	}
}

// A template too big for any address falls back to today's own body: the template isn't there,
// and the line that says where the change comes from stays.
func TestOversizedTemplateFallsBack(t *testing.T) {
	e, gh := setupGitHub(t)
	e.outbox.WithGitHub(e.app, "https://zunft.example.com", false)
	if err := gh.SetPullTemplate("example-org", "stats", map[string]string{
		".github/pull_request_template.md": strings.Repeat("## Heading\n\nA paragraph the form's address has no room for.\n\n", 4000),
	}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cs := e.changeSet(t, "median.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	it, _ = e.outbox.Get(ctx, it.ID)
	form, err := url.Parse(it.OpenPullURL)
	if err != nil || it.OpenPullURL == "" || len(it.OpenPullURL) > githubapp.MaxPullURL {
		t.Fatalf("the form's address is %d bytes: %v", len(it.OpenPullURL), err)
	}
	body := form.Query().Get("body")
	if strings.Contains(body, "## Heading") {
		t.Errorf("the oversized template leaked into the form:\n%s", body)
	}
	if !strings.Contains(body, "[Add Median](https://zunft.example.com/work/tasks/"+e.wi.ID.String()+")") ||
		!strings.Contains(body, "Lena Hoffmann approved pushing it in Zunft.") {
		t.Errorf("the fallback body lost the attribution:\n%s", body)
	}
}
