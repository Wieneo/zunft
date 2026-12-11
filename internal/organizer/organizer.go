// Package organizer plans work that doesn't fit one run (work-organizer.md). For now: large
// reviews. Plain code counts the change and splits it by directory, so files that belong together
// stay together; the plan is data that the runs package executes within hard limits.
package organizer

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"zunft/internal/gitx"
)

// ChangedFile is one changed file and how big its diff is.
type ChangedFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Bytes   int    `json:"bytes"` // of its diff
	Binary  bool   `json:"binary"`
}

// Tokens estimates a diff's tokens from its size: about four bytes per token for code.
func Tokens(bytes int) int { return (bytes + 3) / 4 }

// Count lists what changed between base and head (as git diff base...head shows it) in a
// clone, with each file's diff size.
func Count(ctx context.Context, dir, base, head string) ([]ChangedFile, error) {
	for _, ref := range []string{base, head} {
		if _, err := gitx.Git(ctx, dir, "", "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
			return nil, fmt.Errorf("%q is neither a branch, a tag nor a commit of the repository", ref)
		}
	}
	rng := base + "..." + head
	stat, err := gitx.Output(ctx, dir, "", "diff", "--numstat", "-z", "--no-renames", rng, "--")
	if err != nil {
		return nil, err
	}
	// -z: "added\tdeleted\tpath\0" per file; "-\t-\tpath" for binary files.
	var files []ChangedFile
	for rec := range strings.SplitSeq(strings.TrimRight(stat, "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("unexpected git diff --numstat output %q", rec)
		}
		f := ChangedFile{Path: parts[2], Binary: parts[0] == "-"}
		f.Added, _ = strconv.Atoi(parts[0])
		f.Deleted, _ = strconv.Atoi(parts[1])
		files = append(files, f)
	}
	diff, err := gitx.Output(ctx, dir, "", "diff", "--no-color", "--no-ext-diff", "--no-renames", rng, "--")
	if err != nil {
		return nil, err
	}
	// The diff lists the files in the same order as --numstat, each starting with "diff --git ".
	i := -1
	for line := range strings.SplitAfterSeq(diff, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			i++
		}
		if i >= 0 && i < len(files) {
			files[i].Bytes += len(line)
		}
	}
	return files, nil
}

// Limits bound a plan.
type Limits struct {
	// PartTokens is the most diff one run reviews: a change up to this size gets one run, a
	// larger one is split into parts of at most this size.
	PartTokens int
	MaxParts   int
}

// PlanPart is one run's share of a review.
type PlanPart struct {
	Title  string   `json:"title"`
	Files  []string `json:"files"`
	Tokens int      `json:"tokens"`
}

// Plan says how to review a change.
type Plan struct {
	Files   []ChangedFile `json:"files"`
	Skipped []string      `json:"skipped"` // lock files, vendored and generated code: not reviewed
	Tokens  int           `json:"tokens"`  // of the reviewed files' diffs
	// Parts is empty when one run reviews the whole change.
	Parts []PlanPart `json:"parts"`
}

var ErrTooLarge = errors.New("too large to review")

// Split plans a review: one run if the change fits, else parts. A directory's files stay in one
// part unless the directory alone is larger than a part; neighbouring directories share a part
// while it has room.
func Split(files []ChangedFile, l Limits) (Plan, error) {
	p := Plan{Files: files, Skipped: []string{}}
	var reviewed []ChangedFile
	for _, f := range files {
		if skipped(f.Path) {
			p.Skipped = append(p.Skipped, f.Path)
			continue
		}
		reviewed = append(reviewed, f)
		p.Tokens += Tokens(f.Bytes)
	}
	if p.Tokens <= l.PartTokens {
		return p, nil
	}

	// Units: a directory's files, or a share of a directory larger than a part.
	slices.SortFunc(reviewed, func(a, b ChangedFile) int { return strings.Compare(a.Path, b.Path) })
	type unit struct {
		files  []string
		tokens int
	}
	var units []unit
	byDir := map[string][]ChangedFile{}
	var dirs []string
	for _, f := range reviewed {
		d := path.Dir(f.Path)
		if _, ok := byDir[d]; !ok {
			dirs = append(dirs, d)
		}
		byDir[d] = append(byDir[d], f)
	}
	for _, d := range dirs {
		u := unit{}
		for _, f := range byDir[d] {
			t := Tokens(f.Bytes)
			if len(u.files) > 0 && u.tokens+t > l.PartTokens {
				units = append(units, u)
				u = unit{}
			}
			u.files = append(u.files, f.Path)
			u.tokens += t
		}
		units = append(units, u)
	}
	// Parts: consecutive units, in path order, while they fit.
	var cur PlanPart
	for _, u := range units {
		if len(cur.Files) > 0 && cur.Tokens+u.tokens > l.PartTokens {
			p.Parts = append(p.Parts, cur)
			cur = PlanPart{}
		}
		cur.Files = append(cur.Files, u.files...)
		cur.Tokens += u.tokens
	}
	p.Parts = append(p.Parts, cur)
	if len(p.Parts) > l.MaxParts {
		return p, fmt.Errorf("%w: %d files with about %d tokens of diff need %d parts, more than the %d a review may have. Split the change into smaller ones",
			ErrTooLarge, len(reviewed), p.Tokens, len(p.Parts), l.MaxParts)
	}
	for i := range p.Parts {
		p.Parts[i].Title = title(p.Parts[i].Files)
	}
	return p, nil
}

// skipped: files nobody reviews line by line.
func skipped(p string) bool {
	base := path.Base(p)
	switch base {
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "Cargo.lock", "poetry.lock", "uv.lock", "Gemfile.lock", "composer.lock":
		return true
	}
	if strings.HasSuffix(base, ".pb.go") || strings.HasSuffix(base, "_gen.go") || strings.HasPrefix(base, "zz_generated") ||
		strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css") {
		return true
	}
	for _, dir := range []string{"vendor/", "node_modules/", "third_party/"} {
		if strings.HasPrefix(p, dir) || strings.Contains(p, "/"+dir) {
			return true
		}
	}
	return false
}

// title names a part by its directories: "internal/api", or "internal/api, internal/core and 2
// more".
func title(files []string) string {
	var dirs []string
	for _, f := range files {
		d := path.Dir(f)
		if d == "." {
			d = "top level"
		}
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	switch len(dirs) {
	case 1:
		return dirs[0]
	case 2:
		return dirs[0] + " and " + dirs[1]
	case 3:
		return dirs[0] + ", " + dirs[1] + " and " + dirs[2]
	}
	return fmt.Sprintf("%s, %s and %d more", dirs[0], dirs[1], len(dirs)-2)
}
