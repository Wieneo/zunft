// Package changeset checks the git bundle an Engineer run uploaded, before anyone sees it: it
// must build on the commit the run started from, carry exactly one zunft/ branch and contain
// no secrets. It also produces the diff for the UI.
package changeset

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/zricethezav/gitleaks/v8/detect"

	"zunft/internal/engineer"
	"zunft/internal/gitauth"
	"zunft/internal/gitx"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// MaxDiff is how much of the diff is kept for the UI.
const MaxDiff = 2 << 20

// Checker checks change sets. It's safe for concurrent use.
type Checker struct {
	// Auth is each repository's credential for its remote.
	Auth gitauth.Lookup
	// Cache is the repo cache; nil clones from the remote each time.
	Cache *repocache.Cache

	once     sync.Once
	detector *detect.Detector
	initErr  error
}

// Result is what the checks found.
type Result struct {
	Checks []engineer.Check
	Files  []engineer.File
	Diff   string
}

// Check runs every check on a change set; a failed check is a result, not an error. An error
// means the checks couldn't run, e.g. the remote wasn't reachable.
func (c *Checker) Check(ctx context.Context, r runs.Repo, cs engineer.ChangeSet, bundle []byte) (Result, error) {
	var res Result
	add := func(name string, ok bool, detail string) {
		res.Checks = append(res.Checks, engineer.Check{Name: name, OK: ok, Detail: detail})
	}

	dir, err := os.MkdirTemp("", "zunft-changeset-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "change.bundle")
	if err := os.WriteFile(file, bundle, 0o600); err != nil {
		return res, err
	}
	var header string
	if c.Auth != nil {
		cred, err := c.Auth(ctx, r.ID)
		if err != nil {
			return Result{}, fmt.Errorf("the repository's credential: %w", err)
		}
		header = cred.Header()
	}
	repo, cleanup, err := repocache.CloneFor(ctx, c.Cache, header, repocache.Repo{ID: r.ID, Remote: r.Remote, DefaultBranch: r.DefaultBranch})
	if err != nil {
		return res, err
	}
	defer cleanup()

	// The commit the run started from must be in the repository.
	base := cs.BaseSHA
	if _, err := gitx.Git(ctx, repo, "", "cat-file", "-e", base+"^{commit}"); err != nil {
		if _, err := gitx.Git(ctx, repo, header, "fetch", "--quiet", "origin", base); err != nil {
			add("Starts from the run's commit", false, fmt.Sprintf("The commit the run started from, %s, isn't in the repository.", short(base)))
			return res, nil
		}
	}

	// Exactly one branch, the run's, at the commit the runner reported.
	heads, err := gitx.Git(ctx, repo, "", "bundle", "list-heads", file)
	if err != nil {
		add("One zunft/ branch", false, "The file isn't a git bundle.")
		return res, nil
	}
	refs := strings.Split(strings.TrimSpace(heads), "\n")
	want := cs.HeadSHA + " refs/heads/" + cs.Branch
	if len(refs) != 1 || refs[0] != want || !strings.HasPrefix(cs.Branch, "zunft/") {
		add("One zunft/ branch", false, fmt.Sprintf("Expected only %s at %s; the bundle has: %s.", cs.Branch, short(cs.HeadSHA), strings.Join(refs, ", ")))
		return res, nil
	}
	add("One zunft/ branch", true, cs.Branch)

	// It must apply on top of the run's commit.
	if _, err := gitx.Git(ctx, repo, "", "bundle", "verify", "--quiet", file); err != nil {
		add("Starts from the run's commit", false, "The bundle needs commits the repository doesn't have.")
		return res, nil
	}
	if _, err := gitx.Git(ctx, repo, "", "fetch", "--quiet", file, "refs/heads/"+cs.Branch+":refs/zunft/check"); err != nil {
		return res, err
	}
	if _, err := gitx.Git(ctx, repo, "", "merge-base", "--is-ancestor", base, cs.HeadSHA); err != nil {
		add("Starts from the run's commit", false, fmt.Sprintf("%s doesn't build on %s, the commit the run started from.", cs.Branch, short(base)))
		return res, nil
	}
	count, err := gitx.Git(ctx, repo, "", "rev-list", "--count", base+".."+cs.HeadSHA)
	if err != nil {
		return res, err
	}
	commits := "commits"
	if count == "1" {
		commits = "commit"
	}
	add("Starts from the run's commit", true, fmt.Sprintf("%s %s on top of %s.", count, commits, short(base)))

	// What changed. Blobs the partial clone lacks come from the remote.
	numstat, err := gitx.Output(ctx, repo, header, "diff", "--numstat", "--no-renames", base, cs.HeadSHA)
	if err != nil {
		return res, err
	}
	res.Files = parseNumstat(numstat)

	diff, err := gitx.Output(ctx, repo, header, "diff", "--no-color", "--no-ext-diff", "--no-renames", base, cs.HeadSHA)
	if err != nil {
		return res, err
	}

	// Secrets in what the change adds. Findings name the rule and file, never the secret.
	found, err := c.secrets(diff)
	if err != nil {
		return res, err
	}
	if len(found) > 0 {
		add("No secrets", false, "gitleaks found "+strings.Join(found, ", ")+".")
	} else {
		add("No secrets", true, "")
	}

	if len(diff) > MaxDiff {
		diff = diff[:MaxDiff] + "\n… the diff is longer; download the bundle for all of it.\n"
	}
	res.Diff = diff
	return res, nil
}

// secrets scans the lines the diff adds, file by file.
func (c *Checker) secrets(diff string) ([]string, error) {
	c.once.Do(func() { c.detector, c.initErr = detect.NewDetectorDefaultConfig() })
	if c.initErr != nil {
		return nil, c.initErr
	}
	added := map[string]*strings.Builder{}
	var order []string
	file := ""
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "+") && file != "":
			if added[file] == nil {
				added[file] = &strings.Builder{}
				order = append(order, file)
			}
			added[file].WriteString(line[1:] + "\n")
		}
	}
	var found []string
	for _, f := range order {
		for _, finding := range c.detector.DetectString(added[f].String()) {
			found = append(found, fmt.Sprintf("%s in %s", finding.RuleID, f))
		}
	}
	slices.Sort(found)
	return slices.Compact(found), nil
}

func parseNumstat(s string) []engineer.File {
	files := []engineer.File{}
	for line := range strings.SplitSeq(strings.TrimSpace(s), "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			continue
		}
		added, _ := strconv.Atoi(f[0]) // "-" for binary files
		deleted, _ := strconv.Atoi(f[1])
		files = append(files, engineer.File{Path: f[2], Added: added, Deleted: deleted})
	}
	return files
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
