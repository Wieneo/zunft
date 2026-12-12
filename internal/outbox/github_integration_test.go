package outbox_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/engineer"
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
	svc := agents.New(pool, runs.Config{TokenBudget: 1000, EngineerTimeout: time.Hour, MaxChangeSetBytes: 1 << 20, AllowLocalRepos: true}, q, slog.Default())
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
	ob.WithGitHub(app, "https://zunft.example.com")
	return &env{pool: pool, svc: svc, outbox: ob, queue: q, user: u, remote: remote, wi: wi}, gh
}

// After the ack, the outbox pushes with the App's token that can write and opens a draft pull
// request naming the engineer (D34); a newer change of the same ticket updates it.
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
	if it.Status != "done" || !strings.Contains(it.Result, "Opened draft pull request #1") {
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
	if err != nil || wi.PullRequest == nil || wi.PullRequest.Number != 1 || wi.PullRequest.State != "open" || !wi.PullRequest.Draft || wi.PullRequest.HeadSHA != cs.HeadSHA {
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
	if it2.Status != "done" || !strings.Contains(it2.Result, "Updated pull request #1") {
		t.Fatalf("second push: %+v", it2)
	}
	p = gh.Pull("example-org", "stats", 1)
	if len(gh.Pulls("example-org", "stats")) != 1 || p.HeadSHA != cs2.HeadSHA || len(p.Comments) != 1 || !strings.Contains(p.Comments[0].Body, "Lena Hoffmann approved it") {
		t.Fatalf("after the second push: %+v", p)
	}
}
