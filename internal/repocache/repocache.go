// Package repocache is the worker's clone of each repository (the repo cache): a bare clone with
// every branch and tag, fetched regularly. Catalog discovery and the sweeps read from it; checking
// and pushing a change set work in a temporary clone that shares its objects. Runs never touch it.
package repocache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"zunft/internal/gitauth"
	"zunft/internal/gitx"
)

// Repo is what the cache needs of a repository.
type Repo struct {
	ID            uuid.UUID
	Remote        string
	DefaultBranch string
}

type Cache struct {
	Dir string
	// Auth is each repository's credential for its remote.
	Auth gitauth.Lookup
	// A clone fetched longer ago than this is fetched again before use.
	MaxAge time.Duration

	mu     sync.Mutex
	locks  map[uuid.UUID]*sync.Mutex
	synced map[uuid.UUID]time.Time
}

func New(dir string, auth gitauth.Lookup, maxAge time.Duration) *Cache {
	return &Cache{Dir: dir, Auth: auth, MaxAge: maxAge, locks: map[uuid.UUID]*sync.Mutex{}, synced: map[uuid.UUID]time.Time{}}
}

func (c *Cache) lock(id uuid.UUID) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.locks[id]
	if !ok {
		l = &sync.Mutex{}
		c.locks[id] = l
	}
	return l
}

// Path is where a repository's clone lives.
func (c *Cache) Path(id uuid.UUID) string { return filepath.Join(c.Dir, id.String()+".git") }

// Sync fetches a repository into the cache and returns its default branch's commit.
func (c *Cache) Sync(ctx context.Context, r Repo) (string, error) {
	l := c.lock(r.ID)
	l.Lock()
	defer l.Unlock()
	dir := c.Path(r.ID)
	header, err := c.header(ctx, r.ID)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(c.Dir, 0o700); err != nil {
			return "", err
		}
		tmp := dir + ".new"
		_ = os.RemoveAll(tmp)
		if _, err := gitx.Git(ctx, "", header, "clone", "--quiet", "--bare", r.Remote, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return "", err
		}
		// A bare clone keeps no fetch rule; with one, later fetches update branches and tags.
		if _, err := gitx.Git(ctx, tmp, "", "config", "remote.origin.fetch", "+refs/heads/*:refs/heads/*"); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, dir); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	} else {
		if _, err := gitx.Git(ctx, dir, "", "remote", "set-url", "origin", r.Remote); err != nil {
			return "", err
		}
		if _, err := gitx.Git(ctx, dir, header, "fetch", "--quiet", "--prune", "--tags", "origin"); err != nil {
			return "", err
		}
	}
	head, err := gitx.Git(ctx, dir, "", "rev-parse", "--verify", "refs/heads/"+r.DefaultBranch+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("default branch %s: %w", r.DefaultBranch, err)
	}
	c.mu.Lock()
	c.synced[r.ID] = time.Now()
	c.mu.Unlock()
	return head, nil
}

// Header is a repository's credential as a git header, "" for none.
func (c *Cache) Header(ctx context.Context, id uuid.UUID) (string, error) { return c.header(ctx, id) }

func (c *Cache) header(ctx context.Context, id uuid.UUID) (string, error) {
	if c.Auth == nil {
		return "", nil
	}
	cred, err := c.Auth(ctx, id)
	if err != nil {
		return "", fmt.Errorf("the repository's credential: %w", err)
	}
	return cred.Header(), nil
}

// Fresh returns the clone's path, fetching first if the last fetch is older than MaxAge.
func (c *Cache) Fresh(ctx context.Context, r Repo) (string, error) {
	c.mu.Lock()
	last, ok := c.synced[r.ID]
	c.mu.Unlock()
	if !ok || time.Since(last) > c.MaxAge {
		if _, err := c.Sync(ctx, r); err != nil {
			return "", err
		}
	}
	return c.Path(r.ID), nil
}

// Clone makes a temporary bare clone that shares the cache's objects, for work that adds refs or
// objects, such as checking or pushing a change set. Its origin is the repository's remote.
// The caller removes it with cleanup.
func (c *Cache) Clone(ctx context.Context, r Repo) (dir string, cleanup func(), err error) {
	src, err := c.Fresh(ctx, r)
	if err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp("", "zunft-repo-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	dir = filepath.Join(tmp, "repo.git")
	if _, err := gitx.Git(ctx, "", "", "clone", "--quiet", "--bare", "--shared", src, dir); err != nil {
		cleanup()
		return "", nil, err
	}
	if _, err := gitx.Git(ctx, dir, "", "remote", "set-url", "origin", r.Remote); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

// CloneFor returns a bare clone to work in: from the cache if there is one, else straight from
// the remote. cleanup removes it.
func CloneFor(ctx context.Context, c *Cache, header string, r Repo) (dir string, cleanup func(), err error) {
	if c != nil {
		return c.Clone(ctx, r)
	}
	tmp, err := os.MkdirTemp("", "zunft-repo-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	dir = filepath.Join(tmp, "repo.git")
	if _, err := gitx.Git(ctx, "", header, "clone", "--quiet", "--bare", "--filter=blob:none", r.Remote, dir); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

// Landed says whether what a commit brings is on a branch of the clone at dir (D111). Either the
// commit itself is: after a merge commit or a fast-forward it is one of the branch's ancestors.
// Or its changes are, by other commits: a squash and a rebase make new ones, so the commit never
// shows up on the branch. Then merging it into the branch would change nothing, which is what
// git is asked here, without touching a ref or a working tree.
//
// It says no where it can't tell: when the clone doesn't have the commit, and when the merge
// wouldn't be clean or would change something, as after the same lines changed once more on the
// branch, or after the change was reverted there.
func Landed(ctx context.Context, dir, branch, commit string) bool {
	ref := "refs/heads/" + branch
	if _, err := gitx.Git(ctx, dir, "", "merge-base", "--is-ancestor", commit, ref); err == nil {
		return true
	}
	merged, err := gitx.Output(ctx, dir, "", "merge-tree", "--write-tree", ref, commit)
	if err != nil {
		return false
	}
	tree, err := gitx.Git(ctx, dir, "", "rev-parse", "--verify", "--quiet", ref+"^{tree}")
	if err != nil {
		return false
	}
	result, _, _ := strings.Cut(strings.TrimSpace(merged), "\n")
	return result != "" && result == tree
}

// ConflictFiles is how a commit merges into a branch of the clone at dir: the files both sides
// changed in the same place, nil when it merges cleanly (D133). git is asked with its
// merge-tree, which returns a conflict in an exit status and in the file entries with a stage —
// only a conflict has stages — without touching a ref or a working tree. found says whether git
// could tell: false when the clone hasn't got the commit or the branch, or git answered
// nothing it could read, and no conflict is reported then.
func ConflictFiles(ctx context.Context, dir, branch, commit string) (files []string, found bool, err error) {
	out, err := gitx.Git(ctx, dir, "", "merge-tree", "--write-tree", "--messages", "refs/heads/"+branch, commit)
	if err == nil {
		return nil, true, nil // merges cleanly
	}
	var paths []string
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 4 && (f[2] == "1" || f[2] == "2" || f[2] == "3") && f[3] != "" && !slices.Contains(paths, f[3]) {
			paths = append(paths, f[3])
		}
	}
	if len(paths) == 0 {
		return nil, false, nil // a conflict message, or git's; nothing to name
	}
	return paths, true, nil
}

// Files lists the files at a commit.
func Files(ctx context.Context, dir, rev string) ([]string, error) {
	out, err := gitx.Output(ctx, dir, "", "ls-tree", "-r", "--name-only", "-z", rev)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(out, "\x00"), "\x00"), nil
}

// ReadFile returns a file at a commit, at most limit bytes.
func ReadFile(ctx context.Context, dir, rev, path string, limit int) ([]byte, error) {
	out, err := gitx.Output(ctx, dir, "", "show", rev+":"+path)
	if err != nil {
		return nil, err
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return []byte(out), nil
}
