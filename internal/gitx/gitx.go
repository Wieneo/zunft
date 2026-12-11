// Package gitx clones repositories and resolves refs with the git command, for the runner
// and the worker.
package gitx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Git runs git in dir. A non-empty header (e.g. "Authorization: Bearer …") goes with every
// request to a remote and is never stored in the repository's config.
func Git(ctx context.Context, dir, header string, args ...string) (string, error) {
	if header != "" {
		args = append([]string{"-c", "http.extraHeader=" + header}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("git %s: %v: %s", args[0], err, s)
	}
	return s, nil
}

// Clone clones url into dir without checking anything out.
// Output runs git and returns its standard output untrimmed, e.g. a diff; standard error
// goes only into the error.
func Output(ctx context.Context, dir, header string, args ...string) (string, error) {
	if header != "" {
		args = append([]string{"-c", "http.extraHeader=" + header}, args...)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func Clone(ctx context.Context, url, dir, header string) error {
	_, err := Git(ctx, "", header, "clone", "--quiet", "--no-checkout", url, dir)
	return err
}

// Resolve finds the commit a branch, tag or commit stands for in a clone, fetching it from
// origin if the clone doesn't have it yet.
func Resolve(ctx context.Context, dir, header, ref string) (string, error) {
	for _, candidate := range []string{"origin/" + ref, ref} {
		if sha, err := Git(ctx, dir, "", "rev-parse", "--verify", "--quiet", candidate+"^{commit}"); err == nil {
			return sha, nil
		}
	}
	if _, err := Git(ctx, dir, header, "fetch", "--quiet", "origin", ref); err == nil {
		return Git(ctx, dir, "", "rev-parse", "--verify", "--quiet", "FETCH_HEAD^{commit}")
	}
	return "", fmt.Errorf("%q is neither a branch, a tag nor a commit of the repository", ref)
}
