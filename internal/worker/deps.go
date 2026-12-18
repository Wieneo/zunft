package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"zunft/internal/core"
	"zunft/internal/dependencies"
	"zunft/internal/enum"
	"zunft/internal/fetch"
	"zunft/internal/gitx"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/sandbox"
)

// Dependency requests (D99): the worker compares a request's files with the run's base commit,
// and runs the fetch sandbox once a request is approved, on its own or by a person.

// FetchDeps configure dependency requests on this worker.
type FetchDeps struct {
	Store *fetch.Store
	// Holder names this worker; URL is its internal address as sandboxes reach it.
	Holder string
	URL    string
	// Image is the runner image fetches run in; results differ by it.
	Image string
	// Timeout bounds one fetch; Parallel is how many run at once on this worker.
	Timeout  time.Duration
	Parallel int
}

// QueueFetch is the queue fetches wait in: they take minutes, and mustn't hold up other jobs.
const QueueFetch = "fetch"

func (q RunQueue) EnqueueDependencyCheck(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := q.Client.InsertTx(ctx, tx, DependencyCheckArgs{RequestID: id}, nil)
	return err
}

func (q RunQueue) EnqueueDependencyFetch(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := q.Client.InsertTx(ctx, tx, DependencyFetchArgs{RequestID: id}, nil)
	return err
}

// DependencyCheckArgs compares a request's files with the run's base commit.
type DependencyCheckArgs struct {
	RequestID uuid.UUID `json:"requestId"`
}

func (DependencyCheckArgs) Kind() string { return "dependency_check" }

func (DependencyCheckArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 1} }

type dependencyCheckWorker struct {
	river.WorkerDefaults[DependencyCheckArgs]
	runs  *runs.Service
	deps  *dependencies.Service
	cache *repocache.Cache
	image string
	log   *slog.Logger
}

func (w *dependencyCheckWorker) Work(ctx context.Context, job *river.Job[DependencyCheckArgs]) error {
	id := job.Args.RequestID
	d, err := w.deps.DependencyRequest(ctx, id)
	if err != nil || d.Status != enum.DependencyChecking {
		return err
	}
	check, err := w.check(ctx, d)
	if err != nil {
		_, ferr := w.deps.FailDependencies(ctx, id, "Couldn't compare the files with the base commit: "+err.Error())
		return ferr
	}
	_, err = w.deps.RecordDependencyCheck(ctx, id, check)
	return err
}

func (w *dependencyCheckWorker) check(ctx context.Context, d dependencies.DependencyRequest) (dependencies.DependencyCheck, error) {
	files, err := w.deps.DependencyFiles(ctx, d.ID)
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	run, err := w.runs.Run(ctx, d.RunID)
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	repo, base, _, err := w.runs.Change(ctx, run)
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	dir, err := w.cache.Fresh(ctx, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	header, err := w.cache.Header(ctx, repo.ID)
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	sha, err := gitx.Resolve(ctx, dir, header, base)
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	changes, err := compareFiles(ctx, dir, sha, files)
	if err != nil {
		return dependencies.DependencyCheck{}, err
	}
	content, cache := dependencies.DependencyKeys(repo.ID, d.Command, files, w.image)
	return dependencies.DependencyCheck{BaseSHA: sha, Changes: changes, ContentKey: content, CacheKey: cache}, nil
}

// The most of one file's diff the Inbox shows.
const maxDiff = 64 << 10

// compareFiles compares files with the commit sha in the clone dir.
func compareFiles(ctx context.Context, dir, sha string, files []dependencies.DependencyFile) ([]dependencies.FileChange, error) {
	out := make([]dependencies.FileChange, 0, len(files))
	for _, f := range files {
		c := dependencies.FileChange{Path: f.Path}
		old, exists, err := fileAt(ctx, dir, sha, f.Path)
		switch {
		case err != nil:
			return nil, err
		case !exists:
			c.Change = "new"
		case old == f.Content:
			c.Change = "unchanged"
		default:
			c.Change = "changed"
		}
		if c.Change != "unchanged" {
			if c.Diff, err = diff(ctx, old, f.Content); err != nil {
				return nil, err
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// fileAt returns a file at a commit, and whether it exists there.
func fileAt(ctx context.Context, dir, sha, path string) (string, bool, error) {
	if _, err := gitx.Git(ctx, dir, "", "cat-file", "-e", sha+":"+path); err != nil {
		return "", false, nil
	}
	b, err := repocache.ReadFile(ctx, dir, sha, path, dependencies.MaxDependencyBytes+1)
	return string(b), true, err
}

// diff is a unified diff from old to new, without git's header lines.
func diff(ctx context.Context, old, new string) (string, error) {
	tmp, err := os.MkdirTemp("", "zunft-diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	a, b := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	if err := os.WriteFile(a, []byte(old), 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(b, []byte(new), 0o600); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--no-color", "--unified=3", "--", a, b)
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) { // 1: they differ
		return "", fmt.Errorf("git diff: %w", err)
	}
	text := string(out)
	if i := strings.Index(text, "\n@@"); i >= 0 {
		text = text[i+1:]
	}
	if len(text) > maxDiff {
		text = text[:maxDiff] + "\n… (the rest of the diff is left out)\n"
	}
	return text, nil
}

// DependencyFetchArgs runs the fetch of an approved request.
type DependencyFetchArgs struct {
	RequestID uuid.UUID `json:"requestId"`
}

func (DependencyFetchArgs) Kind() string { return "dependency_fetch" }

func (DependencyFetchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 1, Queue: QueueFetch}
}

type dependencyFetchWorker struct {
	river.WorkerDefaults[DependencyFetchArgs]
	runs    *runs.Service
	deps    *dependencies.Service
	backend sandbox.Backend
	cfg     FetchDeps
	log     *slog.Logger
}

func (w *dependencyFetchWorker) Timeout(*river.Job[DependencyFetchArgs]) time.Duration {
	return w.cfg.Timeout + 5*time.Minute
}

func (w *dependencyFetchWorker) Work(ctx context.Context, job *river.Job[DependencyFetchArgs]) error {
	id := job.Args.RequestID
	d, token, err := w.deps.StartDependencyFetch(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		return nil // not approved, or fetched already
	}
	if err != nil {
		return err
	}
	// The same thing fetched before, and kept here: no sandbox needed.
	if c, err := w.deps.CachedDependencyResult(ctx, d, w.cfg.Holder); err != nil {
		return err
	} else if c != nil && c.ExitCode != nil && w.cfg.Store.Has(d.CacheKey) {
		w.runs.Note(ctx, d.RunID, "The same dependencies were fetched before; their result is reused.")
		_, err := w.deps.FinishDependencyFetch(ctx, id, dependencies.FetchResult{
			Holder: w.cfg.Holder, HolderURL: w.cfg.URL, Bytes: c.ResultBytes, ExitCode: *c.ExitCode, Output: c.Output,
		})
		return err
	}
	fetcher, ok := w.backend.(sandbox.Fetcher)
	if !ok {
		_, err := w.deps.FailDependencies(ctx, id, "This deployment's sandbox can't fetch dependencies.")
		return err
	}
	fctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout+2*time.Minute)
	defer cancel()
	out, runErr := fetcher.Fetch(fctx, sandbox.FetchSpec{RequestID: id, Token: token, URL: w.cfg.URL, Timeout: w.cfg.Timeout})
	bg := context.WithoutCancel(ctx)
	now, err := w.deps.DependencyRequest(bg, id)
	if err != nil {
		return err
	}
	if now.Status == enum.DependencyFetching {
		reason := "The fetch sandbox ended without sending a result."
		if runErr != nil {
			reason = fmt.Sprintf("%s %v.", reason, runErr)
		}
		if out != "" {
			reason += " Its output: " + out
		}
		_, err = w.deps.FailDependencies(bg, id, reason)
	}
	return err
}
