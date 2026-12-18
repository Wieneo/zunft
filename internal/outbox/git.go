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

// refused says why a push with a lease was refused: because the branch moved, with where it is
// now, or for the server's own reason (a rule of the repository) when it is still where the
// change starts. A branch that moved is fetched into the repo cache, for the run that puts the
// change on top of it (D137).
func (g *GitPusher) refused(ctx context.Context, repo runs.Repo, clone, header, branch, lease string, pushErr error) error {
	out, err := gitx.Git(ctx, clone, header, "ls-remote", "origin", "refs/heads/"+branch)
	if err != nil {
		// The remote doesn't say where the branch is: what git said about the push is all there
		// is to go on, and it is tried again like any error.
		return fmt.Errorf("someone else pushed to %s after %s, so Zunft didn't push over it", branch, lease[:min(8, len(lease))])
	}
	now := ""
	if f := strings.Fields(out); len(f) > 0 {
		now = f[0]
	}
	if now == lease {
		return pushErr
	}
	if now != "" && g.Cache != nil {
		_, _ = g.Cache.Sync(ctx, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
	}
	return &Moved{Branch: branch, From: lease, To: now}
}

// Moved asks a repository where branches are now. at names, for each branch, the commit a
// waiting push goes on top of; the answer has the branches that are at another commit, with
// that commit. A branch that is gone is left out. Where one moved, the repo cache is fetched,
// for the run that goes on from the branch's new head (D137).
func (g *GitPusher) Moved(ctx context.Context, repo runs.Repo, at map[string]string) (map[string]string, error) {
	if len(at) == 0 {
		return nil, nil
	}
	header, err := g.header(ctx, repo)
	if err != nil {
		return nil, err
	}
	args := []string{"ls-remote", repo.Remote}
	for branch := range at {
		args = append(args, "refs/heads/"+branch)
	}
	out, err := gitx.Output(ctx, "", header, args...)
	if err != nil {
		return nil, err
	}
	moved := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		branch := strings.TrimPrefix(f[1], "refs/heads/")
		if want, ok := at[branch]; ok && f[0] != want {
			moved[branch] = f[0]
		}
	}
	if len(moved) > 0 && g.Cache != nil {
		_, _ = g.Cache.Sync(ctx, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
	}
	return moved, nil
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

// Moved is the error of a push that was refused because the branch is no longer at the commit
// the change goes on top of: someone else pushed to it since, or it is gone.
type Moved struct {
	Branch string
	// From is the commit the change goes on top of; To is where the branch is now, empty when
	// it is gone.
	From, To string
}

func (m *Moved) Error() string {
	from := m.From[:min(8, len(m.From))]
	if m.To == "" {
		return fmt.Sprintf("%s is gone from the repository, so Zunft didn't push the change that goes on top of %s", m.Branch, from)
	}
	return fmt.Sprintf("someone else pushed to %s after %s, so Zunft didn't push over it", m.Branch, from)
}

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
				return "", g.refused(ctx, repo, clone, header, cs.Branch, lease, err)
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
