package sources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	gitlab "gitlab.com/gitlab-org/api/client-go/v3"

	"zunft/internal/githubapp"
)

// Remote is a repository as its server lists it.
type Remote struct {
	ExternalID    string // the server's id, stable across renames
	Path          string // org/repo, group/subgroup/project
	CloneURL      string // https
	DefaultBranch string
	Archived      bool
	Empty         bool // nothing to clone yet
}

// list asks a source's server for its repositories.
func list(ctx context.Context, client *http.Client, kind, server, scope, token string) ([]Remote, error) {
	switch kind {
	case "github":
		return listGitHub(ctx, client, server, scope, token)
	case "gitlab":
		return listGitLab(ctx, client, server, scope, token)
	}
	return nil, fmt.Errorf("unknown source kind %q", kind)
}

// listGitHub lists an organisation's repositories, or a user's if there's no such
// organisation. github.com uses api.github.com; any other server is GitHub Enterprise.
func listGitHub(ctx context.Context, client *http.Client, server, scope, token string) ([]Remote, error) {
	opts := []github.ClientOptionsFunc{github.WithHTTPClient(client), github.WithUserAgent("zunft")}
	if token != "" {
		opts = append(opts, github.WithAuthToken(token))
	}
	if u, err := url.Parse(server); err == nil && !strings.EqualFold(u.Host, "github.com") {
		opts = append(opts, github.WithEnterpriseURLs(server, server))
	}
	gh, err := github.NewClient(opts...)
	if err != nil {
		return nil, err
	}
	var out []Remote
	add := func(repos []*github.Repository) {
		for _, r := range repos {
			out = append(out, Remote{
				ExternalID: strconv.FormatInt(r.GetID(), 10), Path: r.GetFullName(), CloneURL: r.GetCloneURL(),
				DefaultBranch: r.GetDefaultBranch(), Archived: r.GetArchived() || r.GetDisabled(),
			})
		}
	}
	org := &github.RepositoryListByOrgOptions{Type: "all", PerPage: 100}
	for {
		repos, res, err := gh.Repositories.ListByOrg(ctx, scope, org)
		if res != nil && res.StatusCode == http.StatusNotFound && org.Page == 0 {
			return listGitHubUser(ctx, gh, scope, add, &out)
		}
		if err != nil {
			return nil, apiError("GitHub", err)
		}
		add(repos)
		if res.NextPage == 0 {
			return out, nil
		}
		org.Page = res.NextPage
	}
}

func listGitHubUser(ctx context.Context, gh *github.Client, user string, add func([]*github.Repository), out *[]Remote) ([]Remote, error) {
	opt := &github.RepositoryListByUserOptions{Type: "owner", PerPage: 100}
	for {
		repos, res, err := gh.Repositories.ListByUser(ctx, user, opt)
		if err != nil {
			return nil, apiError("GitHub", err)
		}
		add(repos)
		if res.NextPage == 0 {
			return *out, nil
		}
		opt.Page = res.NextPage
	}
}

// listGitHubViaApp lists the repositories the App sees in an account (D128): those of its
// installation there. ErrNotInstalled: the App isn't installed on it.
func listGitHubViaApp(ctx context.Context, app *githubapp.App, installs []githubapp.Installation, scope string) ([]Remote, error) {
	id, found := int64(0), false
	for _, in := range installs {
		if strings.EqualFold(in.Account, scope) {
			id, found = in.ID, true
			break
		}
	}
	if !found {
		return nil, githubapp.ErrNotInstalled
	}
	repos, err := app.InstallationRepos(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]Remote, 0, len(repos))
	for _, r := range repos {
		out = append(out, Remote{
			ExternalID: strconv.FormatInt(r.ID, 10), Path: r.Owner + "/" + r.Name, CloneURL: r.CloneURL,
			DefaultBranch: r.DefaultBranch, Archived: r.Archived,
		})
	}
	return out, nil
}

// listGitLab lists a group's projects, its subgroups' included.
func listGitLab(ctx context.Context, client *http.Client, server, scope, token string) ([]Remote, error) {
	gl, err := gitlab.NewClient(token, gitlab.WithBaseURL(strings.TrimRight(server, "/")+"/api/v4"),
		gitlab.WithHTTPClient(client), gitlab.WithCustomRetryMax(2))
	if err != nil {
		return nil, err
	}
	opt := &gitlab.ListGroupProjectsOptions{
		PerPage:          100,
		IncludeSubGroups: new(true),
		WithShared:       new(false),
	}
	var out []Remote
	for {
		projects, res, err := gl.Groups.ListGroupProjects(scope, opt, gitlab.WithContext(ctx))
		if err != nil {
			return nil, apiError("GitLab", err)
		}
		for _, p := range projects {
			out = append(out, Remote{
				ExternalID: strconv.FormatInt(p.ID, 10), Path: p.PathWithNamespace, CloneURL: p.HTTPURLToRepo,
				DefaultBranch: p.DefaultBranch, Archived: p.Archived, Empty: p.EmptyRepo,
			})
		}
		if res.NextPage == 0 {
			return out, nil
		}
		opt.Page = res.NextPage
	}
}

// apiError says what went wrong in words an engineer can act on.
func apiError(server string, err error) error {
	var ghErr *github.ErrorResponse
	var glErr *gitlab.ErrorResponse
	status := 0
	switch {
	case errors.As(err, &ghErr) && ghErr.Response != nil:
		status = ghErr.Response.StatusCode
	case errors.As(err, &glErr) && glErr.Response != nil:
		status = glErr.Response.StatusCode
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("%s refused the token (401): it's wrong or expired", server)
	case http.StatusForbidden:
		return fmt.Errorf("%s refused access (403): the token lacks read access, or the rate limit is reached", server)
	case http.StatusNotFound:
		return fmt.Errorf("%s doesn't know this organisation or group, or the token can't see it (404)", server)
	}
	if rl, ok := errors.AsType[*github.RateLimitError](err); ok {
		return fmt.Errorf("GitHub's rate limit is reached until %s", rl.Rate.Reset.Format(time.Kitchen))
	}
	return fmt.Errorf("%s: %w", server, err)
}
