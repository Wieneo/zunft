package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"zunft/internal/gitx"
)

// The runner's part of dependency requests (D99): it sends a request's files as the run has
// them, unpacks results fetched for the run, repeats earlier requests before the agent starts,
// and puts a paused change's commits on the branch of a run that continues it.

// DependencyReplay is a request the runner repeats before the agent starts.
type DependencyReplay struct {
	Command string   `json:"command"`
	Paths   []string `json:"paths"`
}

type dependencyWork struct {
	ID     string   `json:"id"`
	Status string   `json:"status"`
	Paths  []string `json:"paths"`
	URL    string   `json:"url"`
}

type dependencyRequest struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Command  string `json:"command"`
	Error    string `json:"error"`
	ExitCode *int   `json:"exitCode"`
}

// The most a request's files may hold together (runs.MaxDependencyBytes).
const maxDependencyBytes = 4 << 20

// serveDependencies does the run's dependency work every few seconds until ctx is done.
func (r *runner) serveDependencies(ctx context.Context, dir, repo string) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		r.dependencyStep(ctx, dir, repo)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// dependencyStep sends the files of new requests and unpacks fetched results.
func (r *runner) dependencyStep(ctx context.Context, dir, repo string) {
	var work []dependencyWork
	if err := r.get("/run/v1/dependencies", &work); err != nil {
		r.log.Warn("runner: dependency work", "err", err)
		return
	}
	for _, w := range work {
		switch w.Status {
		case "files":
			if err := r.sendDependencyFiles(repo, w); err != nil {
				r.log.Warn("runner: send dependency files", "request", w.ID, "err", err)
			}
		case "ready":
			problem := ""
			u, err := r.unpackDependencies(ctx, dir, repo, w.URL)
			if err != nil {
				problem = err.Error()
			} else {
				r.log.Info("runner: unpacked dependencies", "request", w.ID, "entries", u.entries)
				if left := excludeNew(ctx, repo, u.repoFiles, w.Paths); len(left) > 0 {
					r.note("Left out of commits (in .git/info/exclude; git add -f adds one): " + strings.Join(left, ", "))
				}
			}
			if err := r.post("/run/v1/dependencies/"+w.ID+"/delivered", map[string]string{"problem": problem}); err != nil {
				r.log.Warn("runner: report the unpacking", "request", w.ID, "err", err)
			}
		}
	}
}

// sendDependencyFiles sends a request's files as the checkout has them now.
func (r *runner) sendDependencyFiles(repo string, w dependencyWork) error {
	type file struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	files, missing := []file{}, []string{}
	total := 0
	for _, p := range w.Paths {
		full := filepath.Join(repo, filepath.FromSlash(p))
		fi, err := os.Lstat(full)
		if err != nil || !fi.Mode().IsRegular() {
			missing = append(missing, p)
			continue
		}
		if total += int(fi.Size()); total > maxDependencyBytes {
			return r.post("/run/v1/dependencies/"+w.ID+"/files", map[string]any{
				"problem": fmt.Sprintf("The files hold more than %d MB together; at most %d MB are allowed.", maxDependencyBytes>>20, maxDependencyBytes>>20),
			})
		}
		b, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		files = append(files, file{Path: p, Content: string(b)})
	}
	return r.post("/run/v1/dependencies/"+w.ID+"/files", map[string]any{"files": files, "missing": missing})
}

// unpackDependencies downloads a fetched result from the worker that keeps it and unpacks it
// into the checkout and the home directory.
func (r *runner) unpackDependencies(ctx context.Context, dir, repo, url string) (unpacked, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return unpacked{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return unpacked{}, err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	// No overall timeout: a result can be large; the run's own deadline bounds it.
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return unpacked{}, fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return unpacked{}, fmt.Errorf("download: %s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	return unpack(res.Body, home, repo, []string{dir})
}

// excludeNew keeps what a fetch wrote into the checkout out of commits, unless git ignores it
// already or the request named it (a lock file the command updated belongs in the change): a
// vendored directory or generated code would otherwise go into the change with git add -A. A
// directory the fetch created is left out whole. It returns what it left out.
func excludeNew(ctx context.Context, repo string, written, requested []string) []string {
	if len(written) == 0 {
		return nil
	}
	out, err := gitx.Output(ctx, repo, "", "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil
	}
	untracked := map[string]bool{}
	for p := range strings.SplitSeq(strings.TrimRight(out, "\x00"), "\x00") {
		untracked[p] = true
	}
	tracked := func(dir string) bool {
		files, err := gitx.Output(ctx, repo, "", "ls-files", "--", dir)
		return err != nil || files != ""
	}
	seen := map[string]bool{}
	var left []string
	for _, p := range written {
		if !untracked[p] || slices.Contains(requested, p) {
			continue
		}
		entry := "/" + p
		// A new top-level directory nothing in git lives in: left out whole.
		if top, _, nested := strings.Cut(p, "/"); nested && !tracked(top) {
			entry = "/" + top + "/"
		}
		if !seen[entry] {
			seen[entry] = true
			left = append(left, entry)
		}
	}
	if len(left) == 0 {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(repo, ".git", "info", "exclude"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	defer f.Close()
	if _, err := f.WriteString("# Written by a dependency fetch (Zunft)\n" + strings.Join(left, "\n") + "\n"); err != nil {
		return nil
	}
	return left
}

// The longest the runner waits for one repeated request before the agent starts.
const replayWait = 20 * time.Minute

// replayDependencies repeats earlier requests before the agent starts: the repository's last
// one, or what the run that this one continues fetched. Each goes through only without a person;
// one that would need a person is skipped, and the agent can still ask.
func (r *runner) replayDependencies(ctx context.Context, dir, repo string, list []DependencyReplay) {
	for _, d := range list {
		var req dependencyRequest
		if err := r.postJSON("/run/v1/dependencies", d, &req); err != nil {
			r.note(fmt.Sprintf("Couldn't repeat the dependencies `%s`: %v", d.Command, err))
			continue
		}
		deadline := time.Now().Add(replayWait)
		for !replayDone(req.Status) && time.Now().Before(deadline) && ctx.Err() == nil {
			time.Sleep(2 * time.Second)
			r.dependencyStep(ctx, dir, repo)
			if err := r.get("/run/v1/dependencies/"+req.ID, &req); err != nil {
				r.log.Warn("runner: repeated dependencies", "request", req.ID, "err", err)
			}
		}
		if !replayDone(req.Status) {
			r.note(fmt.Sprintf("Stopped waiting for the dependencies `%s`; the agent starts without them.", d.Command))
		}
	}
}

func replayDone(status string) bool {
	switch status {
	case "delivered", "failed", "skipped", "cancelled", "rejected":
		return true
	}
	return false
}

// postJSON sends JSON to the runner API and decodes the answer.
func (r *runner) postJSON(path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, r.env.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// continueChange puts the commits of the change this run continues on its branch. A run that
// replays them onto another commit (Rebase, D137) only fetches them here: rebase does the rest.
func (r *runner) continueChange(ctx context.Context, dir, repo string, b Briefing) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.env.URL+"/run/v1/previous-change", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	res, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	bundle := filepath.Join(dir, "previous.bundle")
	f, err := os.Create(bundle)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, res.Body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	defer os.Remove(bundle)
	head := res.Header.Get("X-Zunft-Head")
	if !shaPattern(head) {
		return errors.New("the previous change has no head commit")
	}
	// A change that is replayed onto another commit starts from one the clone may not have
	// yet, when the branch it was on was rewritten: the bundle needs it.
	if b.RebaseFrom != "" {
		if _, err := gitx.Resolve(ctx, repo, "Authorization: Bearer "+r.env.Token, b.RebaseFrom); err != nil {
			return fmt.Errorf("the commit the previous change starts from: %w", err)
		}
	}
	if err := runGit(ctx, repo, "fetch", "--quiet", bundle, "+refs/heads/*:refs/zunft/previous/*"); err != nil {
		return err
	}
	if b.Rebase != "" {
		if head != b.Rebase {
			return errors.New("the previous change isn't the one to replay")
		}
		return nil
	}
	if err := runGit(ctx, repo, "reset", "--quiet", "--hard", head); err != nil {
		return err
	}
	r.note("Put the previous run's commits on " + b.Branch + ".")
	return nil
}

func shaPattern(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func runGit(ctx context.Context, dir string, args ...string) error {
	_, err := gitx.Git(ctx, dir, "", args...)
	return err
}
