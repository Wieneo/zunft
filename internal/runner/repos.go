package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"zunft/internal/gitx"
)

// Several repositories (D92): an Engineer run may change the related repositories checked out
// under neighbours/. Each is on the run's branch too; the runner bundles every one the agent
// committed in, and a later run (the next round, or QA reviewing the change) gets their commits
// back on the branch.

// Part is a change in another repository a run starts from (runs.RepoPart on the server's side).
type Part struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Head   string `json:"head"`
}

// repoChange is a change in another repository, as the runner uploads it.
type repoChange struct {
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	BaseSHA string `json:"baseSha"`
	HeadSHA string `json:"headSha"`
	bundle  string
}

func neighbourDir(dir, name string) string { return filepath.Join(dir, "neighbours", name) }

// prepareNeighbours puts each related repository's checkout where the run starts: on the run's
// branch for an Engineer run, from the commit its earlier change started at, with that change's
// commits on it; for a QA run, on the change it reviews. A repository the run doesn't change
// stays as cloned.
func (r *runner) prepareNeighbours(ctx context.Context, dir string, b Briefing) {
	parts := map[string]Part{}
	for _, p := range b.Parts {
		parts[p.Repo] = p
	}
	for _, name := range b.Reads {
		nd := neighbourDir(dir, name)
		if _, err := os.Stat(filepath.Join(nd, ".git")); err != nil {
			continue // not fetched
		}
		p, changed := parts[name]
		if b.Branch == "" && !changed {
			continue
		}
		if err := r.prepareNeighbour(ctx, nd, b, p, changed); err != nil {
			r.note(fmt.Sprintf("Couldn't prepare %s: %v", name, err))
		}
	}
	for name := range parts {
		if _, err := os.Stat(filepath.Join(neighbourDir(dir, name), ".git")); err != nil {
			r.note(fmt.Sprintf("The previous change has commits in %s, which isn't checked out.", name))
		}
	}
}

func (r *runner) prepareNeighbour(ctx context.Context, nd string, b Briefing, p Part, changed bool) error {
	header := "Authorization: Bearer " + r.env.Token
	base := "HEAD"
	if changed {
		// The earlier change started from a commit the shallow clone may not have.
		if _, err := gitx.Git(ctx, nd, "", "rev-parse", "--verify", "--quiet", p.Base+"^{commit}"); err != nil {
			if _, err := gitx.Git(ctx, nd, header, "fetch", "--quiet", "--depth", "1", "origin", p.Base); err != nil {
				return fmt.Errorf("fetch %s: %w", short(p.Base), err)
			}
		}
		base = p.Base
	}
	if _, err := gitx.Git(ctx, nd, "", "branch", "-f", "zunft-base", base); err != nil {
		return err
	}
	branch := b.Branch
	if branch == "" {
		branch = "zunft-head" // a QA run reads the change
	}
	if _, err := gitx.Git(ctx, nd, "", "checkout", "--quiet", "-B", branch, "zunft-base"); err != nil {
		return err
	}
	if b.Branch != "" {
		for k, v := range map[string]string{"user.name": b.GitAuthorName, "user.email": b.GitAuthorEmail} {
			if _, err := gitx.Git(ctx, nd, "", "config", k, v); err != nil {
				return err
			}
		}
	}
	if !changed {
		return nil
	}
	head, err := r.fetchPrevious(ctx, nd, "?repo="+url.QueryEscape(p.Repo))
	if err != nil {
		return err
	}
	if head != p.Head {
		return fmt.Errorf("the bundle's head %s isn't %s", short(head), short(p.Head))
	}
	if _, err := gitx.Git(ctx, nd, "", "reset", "--quiet", "--hard", head); err != nil {
		return err
	}
	r.note(fmt.Sprintf("Put the change's commits in %s on %s.", p.Repo, branch))
	return nil
}

// fetchPrevious fetches a bundle of the change the run starts from into the clone at repo and
// returns its head commit.
func (r *runner) fetchPrevious(ctx context.Context, repo, query string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.env.URL+"/run/v1/previous-change"+query, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	res, err := r.http.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return "", fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	f, err := os.CreateTemp("", "zunft-previous-*.bundle")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err := io.Copy(f, res.Body); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	head := res.Header.Get("X-Zunft-Head")
	if !shaPattern(head) {
		return "", errors.New("the previous change has no head commit")
	}
	if err := runGit(ctx, repo, "fetch", "--quiet", f.Name(), "+refs/heads/*:refs/zunft/previous/*"); err != nil {
		return "", err
	}
	return head, nil
}

// packNeighbours bundles the agent's changes in related repositories, on the run's branch: like
// in the run's own repository, it commits what the agent left uncommitted first. Small models
// often edit files but fail to commit; the change still goes through Zunft's checks, QA and an
// engineer's ack.
func (r *runner) packNeighbours(ctx context.Context, dir string, b Briefing) []repoChange {
	var out []repoChange
	for _, name := range b.Reads {
		nd := neighbourDir(dir, name)
		if _, err := gitx.Git(ctx, nd, "", "rev-parse", "--verify", "--quiet", "zunft-base"); err != nil {
			continue // not prepared for changes
		}
		c, err := r.packNeighbour(ctx, dir, nd, name, b)
		if err != nil {
			r.note(fmt.Sprintf("Couldn't pack the change in %s: %v", name, err))
			continue
		}
		if c != nil {
			out = append(out, *c)
		}
	}
	return out
}

func (r *runner) packNeighbour(ctx context.Context, dir, nd, name string, b Briefing) (*repoChange, error) {
	if st, _ := gitx.Git(ctx, nd, "", "status", "--porcelain"); st != "" {
		if _, err := gitx.Git(ctx, nd, "", "add", "-A"); err != nil {
			return nil, err
		}
		msg := b.Title + "\n\nCommitted by Zunft's runner: the agent left these changes uncommitted."
		if _, err := gitx.Git(ctx, nd, "", "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
			return nil, err
		}
		r.note(fmt.Sprintf("Committed the changes the agent left uncommitted in %s.", name))
	}
	// Commits on another branch go on the run's branch, like in the run's own repository.
	if cur, _ := gitx.Git(ctx, nd, "", "symbolic-ref", "--quiet", "--short", "HEAD"); cur != b.Branch {
		if n, _ := gitx.Git(ctx, nd, "", "rev-list", "--count", "zunft-base..HEAD"); n != "" && n != "0" {
			if _, err := gitx.Git(ctx, nd, "", "branch", "-f", b.Branch, "HEAD"); err != nil {
				return nil, err
			}
		}
	}
	count, err := gitx.Git(ctx, nd, "", "rev-list", "--count", "zunft-base.."+b.Branch)
	if err != nil || count == "0" {
		return nil, err
	}
	c := &repoChange{Repo: name, Branch: b.Branch}
	if c.BaseSHA, err = gitx.Git(ctx, nd, "", "rev-parse", "zunft-base"); err != nil {
		return nil, err
	}
	if c.HeadSHA, err = gitx.Git(ctx, nd, "", "rev-parse", b.Branch); err != nil {
		return nil, err
	}
	c.bundle = filepath.Join(dir, "change-"+name+".bundle")
	if _, err := gitx.Git(ctx, nd, "", "bundle", "create", "--quiet", c.bundle, "zunft-base.."+b.Branch); err != nil {
		return nil, err
	}
	r.note(fmt.Sprintf("Packed %s commit(s) in %s on %s.", count, name, b.Branch))
	return c, nil
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
