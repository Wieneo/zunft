package githubapp

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/go-github/v93/github"
)

// Installation is where the App is installed: an organisation or a person whose repositories
// Zunft can discover through the App (D128).
type Installation struct {
	ID                  int64
	Account             string // the organisation's or person's login
	Type                string // Organization or User
	RepositorySelection string // all or selected
	HTMLURL             string
}

// ListedRepo is a repository the App listed for one installation (D128).
type ListedRepo struct {
	ID            int64
	Owner, Name   string
	DefaultBranch string
	CloneURL      string
	Archived      bool
}

// Installations lists where the App is installed (GET /app/installations), so Zunft knows which
// organisations' repositories it can discover through the App (D128).
func (a *App) Installations(ctx context.Context) ([]Installation, error) {
	var out []Installation
	for page := 1; ; page++ {
		var ins []*github.Installation
		next, err := a.asAppResp(ctx, http.MethodGet, "app/installations?per_page=100&page="+strconv.Itoa(page), nil, &ins)
		if err != nil {
			return nil, fmt.Errorf("the App's installations: %w", err)
		}
		for _, i := range ins {
			out = append(out, Installation{
				ID:                  i.GetID(),
				Account:             i.GetAccount().GetLogin(),
				Type:                i.GetAccount().GetType(),
				RepositorySelection: i.GetRepositorySelection(),
				HTMLURL:             i.GetHTMLURL(),
			})
		}
		if !next {
			return out, nil
		}
	}
}

// InstallationRepos lists the repositories the App can see for one installation (D128): a token
// for the whole installation, then GET /installation/repositories.
func (a *App) InstallationRepos(ctx context.Context, id int64) ([]ListedRepo, error) {
	tok, _, err := a.installationToken(ctx, id, readPermissions, nil)
	if err != nil {
		return nil, err
	}
	client := a.clientWithToken(tok)
	var out []ListedRepo
	opts := &github.ListOptions{PerPage: 100}
	for {
		list, res, err := client.Apps.ListRepos(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("the repositories of the App's installation %d: %w", id, err)
		}
		for _, r := range list.Repositories {
			out = append(out, ListedRepo{
				ID: r.GetID(), Owner: r.GetOwner().GetLogin(), Name: r.GetName(),
				DefaultBranch: r.GetDefaultBranch(), CloneURL: r.GetCloneURL(),
				Archived: r.GetArchived() || r.GetDisabled(),
			})
		}
		if res.NextPage == 0 {
			return out, nil
		}
		opts.Page = res.NextPage
	}
}
