package githubapp

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/go-github/v93/github"
)

// pullTemplatePaths are the places GitHub looks for a repository's pull request template, in
// its own order: the first that holds one is the one its form would show.
var pullTemplatePaths = []string{
	".github/pull_request_template.md",
	".github/PULL_REQUEST_TEMPLATE.md",
	".github/PULL_REQUEST_TEMPLATE/",
	"pull_request_template.md",
	"PULL_REQUEST_TEMPLATE.md",
	"docs/PULL_REQUEST_TEMPLATE.md",
}

// PullTemplate is the repository's pull request template: the content of the first of GitHub's
// candidate paths that exists, in GitHub's precedence. A missing file is a 404, and Zunft moves
// on to the next path; a path that holds no template (an empty .github/PULL_REQUEST_TEMPLATE/
// folder) goes the same way. "" when the repository has none. Read with a read-only token.
func (a *App) PullTemplate(ctx context.Context, r Repo) (string, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return "", err
	}
	for _, path := range pullTemplatePaths {
		tpl, err := templateAt(ctx, gh, r, path)
		if err != nil {
			if !isNotFound(err) {
				return "", err
			}
			continue // GitHub hasn't got such a file: try GitHub's next place
		}
		if tpl != "" {
			return tpl, nil
		}
	}
	return "", nil
}

// templateAt reads one of GitHub's candidate paths: the decoded content of a file, or, for the
// .github/PULL_REQUEST_TEMPLATE/ folder, the first .md file listed in it. "" when the path
// holds no template; a missing path is the 404 of GitHub's contents API.
func templateAt(ctx context.Context, gh *github.Client, r Repo, path string) (string, error) {
	if !strings.HasSuffix(path, "/") {
		file, _, _, err := gh.Repositories.GetContents(ctx, r.Owner, r.Name, path, nil)
		if err != nil {
			return "", err
		}
		if file == nil {
			return "", nil
		}
		return file.GetContent()
	}
	// A folder: each template in it, and the first .md one is GitHub's choice.
	_, files, _, err := gh.Repositories.GetContents(ctx, r.Owner, r.Name, path, nil)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if strings.HasSuffix(strings.ToLower(f.GetName()), ".md") {
			file, _, _, err := gh.Repositories.GetContents(ctx, r.Owner, r.Name, f.GetPath(), nil)
			if err != nil {
				return "", err
			}
			if file == nil {
				continue
			}
			return file.GetContent()
		}
	}
	return "", nil
}

// isNotFound says whether GitHub answered 404, e.g. for a path no file is at.
func isNotFound(err error) bool {
	var e *github.ErrorResponse
	return errors.As(err, &e) && e.Response != nil && e.Response.StatusCode == http.StatusNotFound
}
