package outbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"zunft/internal/engineer"
	"zunft/internal/gitauth"
	"zunft/internal/githubapp"
	"zunft/internal/gitx"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// GitPusher pushes a change set's branch to the repository's own remote: a local repository in
// development, an https remote with the repository's own credentials otherwise, and a repository
// the GitHub App is installed on with the App's token that can write (step 5b).
type GitPusher struct {
	// Lookup resolves a repository's https credentials; nil in development with local remotes.
	Lookup gitauth.Lookup
	// Cache is the repo cache; nil clones from the remote each time.
	Cache *repocache.Cache
	// GitHub is the App; nil without one.
	GitHub *githubapp.App
}

// header is the credential for pushing to a repository.
func (g *GitPusher) header(ctx context.Context, repo runs.Repo) (string, error) {
	if g.GitHub != nil {
		if r, ok := g.GitHub.Covers(repo.Remote); ok {
			c, err := g.GitHub.PushCredential(ctx, r)
			if err == nil || !errors.Is(err, githubapp.ErrNotInstalled) {
				return c.Header(), err
			}
		}
	}
	return gitauth.HeaderFor(ctx, g.Lookup, repo.ID), nil
}

var zunftBranch = regexp.MustCompile(`^zunft/[a-z0-9][a-z0-9._/-]*$`)

func (g *GitPusher) Push(ctx context.Context, repo runs.Repo, cs engineer.ChangeSet, bundle []byte, lease string) (string, error) {
	// Only Zunft's own branches; replacing one pushed earlier for the same ticket is fine.
	if !zunftBranch.MatchString(cs.Branch) {
		return "", fmt.Errorf("refusing to push %q: only zunft/ branches", cs.Branch)
	}
	dir, err := os.MkdirTemp("", "zunft-push-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "change.bundle")
	if err := os.WriteFile(file, bundle, 0o600); err != nil {
		return "", err
	}
	header, err := g.header(ctx, repo)
	if err != nil {
		return "", err
	}
	clone, cleanup, err := repocache.CloneFor(ctx, g.Cache, header, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
	if err != nil {
		return "", err
	}
	defer cleanup()
	// A follow-up fix starts from a commit Zunft pushed earlier, which the cache may not have
	// fetched yet.
	if _, err := gitx.Git(ctx, clone, "", "cat-file", "-e", cs.BaseSHA+"^{commit}"); err != nil {
		if _, err := gitx.Git(ctx, clone, header, "fetch", "--quiet", "origin", cs.BaseSHA); err != nil {
			return "", fmt.Errorf("the commit the change starts from: %w", err)
		}
	}
	ref := "refs/heads/" + cs.Branch
	if _, err := gitx.Git(ctx, clone, "", "fetch", "--quiet", file, "+"+ref+":"+ref); err != nil {
		return "", err
	}
	head, err := gitx.Git(ctx, clone, "", "rev-parse", ref)
	if err != nil {
		return "", err
	}
	if head != cs.HeadSHA {
		return "", errors.New("the bundle's branch isn't at the commit Zunft checked")
	}
	if lease != "" {
		// Only while the branch is still where the change starts from.
		if _, err := gitx.Git(ctx, clone, header, "push", "--quiet", "--force-with-lease="+ref+":"+lease, "origin", ref+":"+ref); err != nil {
			if strings.Contains(err.Error(), "stale info") || strings.Contains(err.Error(), "rejected") {
				return "", fmt.Errorf("someone else pushed to %s after %s, so Zunft didn't push over it", cs.Branch, lease[:min(8, len(lease))])
			}
			return "", err
		}
	} else if _, err := gitx.Git(ctx, clone, header, "push", "--quiet", "origin", "+"+ref+":"+ref); err != nil {
		return "", err
	}
	// The repo cache learns the pushed commit now rather than at its next regular fetch: after a
	// squash merge that deletes the branch, no later fetch would bring it, and Zunft couldn't tell
	// that the change is merged (D111). Failing here is no reason to call the push failed.
	if g.Cache != nil {
		_, _ = g.Cache.Sync(ctx, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
	}
	return fmt.Sprintf("Pushed %s at %s to %s.", cs.Branch, head[:8], repo.Name), nil
}
