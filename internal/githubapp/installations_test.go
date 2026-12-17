package githubapp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
)

// TestInstallationsAndRepos: the App lists where it's installed, and the repositories it can
// see there (D128): the fake's example-org, with the App installed on both repositories.
func TestInstallationsAndRepos(t *testing.T) {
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
	ledger, err := gh.AddRepo("example-org", "ledger-api", map[string]string{"README.md": "hello\n"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	ins, err := app.Installations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ins) != 1 || ins[0].Account != "example-org" || ins[0].Type != "Organization" || ins[0].RepositorySelection != "all" {
		t.Fatalf("installations: %+v", ins)
	}
	repos, err := app.InstallationRepos(ctx, ins[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 {
		t.Fatalf("repos: %+v", repos)
	}
	slices.SortFunc(repos, func(a, b githubapp.ListedRepo) int { return int(a.ID - b.ID) })
	if repos[0].Owner != "example-org" || repos[0].Name != "payments-api" || repos[1].Name != "ledger-api" ||
		repos[1].ID != ledger.ID || repos[1].DefaultBranch != "main" {
		t.Fatalf("repos: %+v", repos)
	}
}
