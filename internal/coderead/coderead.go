// Package coderead reads the repositories' code at their default branch, from the worker's
// clones (the repo cache): a directory's entries, a file's lines, the lines that match a pattern.
// The chat's tools read code with it (D116). It runs git with fixed arguments on a bare clone and
// never a command of the model's, so it needs no sandbox.
package coderead

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/gitx"
	"zunft/internal/repocache"
)

// What one read returns at most: a model's context is small, and it can ask for the rest.
const (
	MaxEntries   = 400
	MaxLines     = 400
	MaxFileChars = 32000
	MaxHits      = 60
	maxLineChars = 300
	maxFileBytes = 4 << 20
	gitTimeout   = 30 * time.Second
)

// Reader reads a repository's code at its default branch.
type Reader interface {
	// List returns the entries of a directory ("" for the root); directories end in "/".
	List(ctx context.Context, repo uuid.UUID, dir string) (Listing, error)
	// Read returns a file's lines from..to, counted from 1 and inclusive; 0 for the start and
	// for as far as one read goes.
	Read(ctx context.Context, repo uuid.UUID, file string, from, to int) (File, error)
	// Search returns the lines that match pattern (an extended regular expression, or plain
	// text where it isn't one), in the files under dir ("" for all) whose name matches files (a
	// file name or a glob such as *.proto, at any depth; "" for all), at most max (0: MaxHits).
	Search(ctx context.Context, repo uuid.UUID, pattern, dir, files string, max int) (Matches, error)
}

type Listing struct {
	Commit  string   `json:"commit"`
	Dir     string   `json:"dir"`
	Entries []string `json:"entries"`
	// More: entries left out beyond MaxEntries.
	More int `json:"more,omitempty"`
}

type File struct {
	Commit string `json:"commit"`
	Path   string `json:"path"`
	// From and To are the lines returned; Lines is how many the file has.
	From  int    `json:"from"`
	To    int    `json:"to"`
	Lines int    `json:"lines"`
	Text  string `json:"text"`
}

type Hit struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type Matches struct {
	Commit string `json:"commit"`
	Hits   []Hit  `json:"hits"`
	// More: there are more matching lines than MaxHits.
	More bool `json:"more,omitempty"`
}

// Local reads from a repo cache on this machine: the worker's.
type Local struct {
	Cache *repocache.Cache
	// Repo looks a repository up, for the clone's remote when there's no clone yet.
	Repo func(ctx context.Context, id uuid.UUID) (repocache.Repo, error)
}

// clone returns the repository's clone and the commit of its default branch. The worker keeps the
// clones in step with their remotes; only a repository without one is fetched here.
func (l *Local) clone(ctx context.Context, id uuid.UUID) (dir, commit string, err error) {
	r, err := l.Repo(ctx, id)
	if err != nil {
		return "", "", err
	}
	dir = l.Cache.Path(id)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); errors.Is(err, os.ErrNotExist) {
		if _, err := l.Cache.Sync(ctx, r); err != nil {
			return "", "", err
		}
	} else if err != nil {
		return "", "", err
	}
	commit, err = gitx.Git(ctx, dir, "", "rev-parse", "--verify", "--quiet", "refs/heads/"+r.DefaultBranch+"^{commit}")
	if err != nil {
		return "", "", core.Invalid("The repository's default branch " + r.DefaultBranch + " isn't in Zunft's clone yet.")
	}
	return dir, commit, nil
}

// clean reads a path inside a repository as a model writes it: "./cmd/", "/cmd" and "cmd" are the
// same directory. Nothing leads out of the repository: "../.." is its root.
func clean(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if strings.ContainsRune(p, 0) {
		return "", core.Invalid("That isn't a path.")
	}
	return path.Clean("/" + p)[1:], nil
}

func (l *Local) List(ctx context.Context, repo uuid.UUID, dir string) (Listing, error) {
	dir, err := clean(dir)
	if err != nil {
		return Listing{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	clone, commit, err := l.clone(ctx, repo)
	if err != nil {
		return Listing{}, err
	}
	tree := commit
	if dir != "" {
		tree = commit + ":" + dir
	}
	out, err := gitx.Output(ctx, clone, "", "ls-tree", "-z", tree)
	if err != nil {
		return Listing{}, core.Invalid("No directory " + dir + " in this repository; list its parent to see what's there.")
	}
	res := Listing{Commit: commit, Dir: dir, Entries: []string{}}
	for e := range strings.SplitSeq(strings.TrimRight(out, "\x00"), "\x00") {
		// "<mode> <type> <object>\t<name>"
		meta, name, ok := strings.Cut(e, "\t")
		if !ok {
			continue
		}
		if len(res.Entries) == MaxEntries {
			res.More++
			continue
		}
		if f := strings.Fields(meta); len(f) > 1 && f[1] == "tree" {
			name += "/"
		}
		res.Entries = append(res.Entries, name)
	}
	return res, nil
}

func (l *Local) Read(ctx context.Context, repo uuid.UUID, file string, from, to int) (File, error) {
	file, err := clean(file)
	if err != nil {
		return File{}, err
	}
	if file == "" {
		return File{}, core.Invalid("Name the file to read.")
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	clone, commit, err := l.clone(ctx, repo)
	if err != nil {
		return File{}, err
	}
	kind, err := gitx.Git(ctx, clone, "", "cat-file", "-t", commit+":"+file)
	if err != nil {
		return File{}, core.Invalid("No file " + file + " in this repository; list its directory to see what's there.")
	}
	if kind != "blob" {
		return File{}, core.Invalid(file + " is a directory; list it instead.")
	}
	if size, err := gitx.Git(ctx, clone, "", "cat-file", "-s", commit+":"+file); err == nil {
		if n, _ := strconv.Atoi(size); n > maxFileBytes {
			return File{}, core.Invalid(file + " is too large to read here; search it for what you're looking for.")
		}
	}
	out, err := gitx.Output(ctx, clone, "", "show", commit+":"+file)
	if err != nil {
		return File{}, err
	}
	if strings.ContainsRune(out, 0) || !utf8.ValidString(out) {
		return File{}, core.Invalid(file + " isn't a text file.")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	res := File{Commit: commit, Path: file, Lines: len(lines)}
	if out == "" {
		res.Lines = 0
		return res, nil
	}
	from = max(from, 1)
	if from > len(lines) {
		return File{}, core.Invalid(file + " has " + strconv.Itoa(len(lines)) + " lines.")
	}
	if to <= 0 || to > len(lines) {
		to = len(lines)
	}
	to = min(max(to, from), from+MaxLines-1)
	var b strings.Builder
	res.From = from
	for i := from; i <= to; i++ {
		line := lines[i-1]
		if b.Len()+len(line) > MaxFileChars && i > from {
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		res.To = i
	}
	res.Text = b.String()
	return res, nil
}

func (l *Local) Search(ctx context.Context, repo uuid.UUID, pattern, dir, files string, max int) (Matches, error) {
	if strings.TrimSpace(pattern) == "" || strings.ContainsAny(pattern, "\x00\n") {
		return Matches{}, core.Invalid("Say what to search for: a word, a phrase or a regular expression, on one line.")
	}
	dir, err := clean(dir)
	if err != nil {
		return Matches{}, err
	}
	files = strings.Trim(strings.TrimSpace(files), "/")
	if strings.ContainsAny(files, "\x00\n:") || strings.Contains(files, "..") {
		return Matches{}, core.Invalid("Name the files by their name or a glob such as *.proto.")
	}
	if max <= 0 || max > MaxHits {
		max = MaxHits
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	clone, commit, err := l.clone(ctx, repo)
	if err != nil {
		return Matches{}, err
	}
	// As an extended regular expression first; one git can't read is searched for as plain text.
	paths := pathspecs(dir, files)
	out, ok, err := grep(ctx, clone, commit, "-E", pattern, paths)
	if err != nil {
		return Matches{}, err
	}
	if !ok {
		if out, _, err = grep(ctx, clone, commit, "-F", pattern, paths); err != nil {
			return Matches{}, err
		}
	}
	res := Matches{Commit: commit, Hits: []Hit{}}
	for row := range strings.SplitSeq(out, "\n") {
		// "<commit>:<path>\0<line>\0<text>"
		f := strings.SplitN(row, "\x00", 3)
		if len(f) != 3 {
			continue
		}
		if len(res.Hits) == max {
			res.More = true
			break
		}
		n, _ := strconv.Atoi(f[1])
		text := strings.TrimSpace(strings.ToValidUTF8(f[2], ""))
		if len(text) > maxLineChars {
			text = text[:maxLineChars] + "…"
		}
		res.Hits = append(res.Hits, Hit{Path: strings.TrimPrefix(f[0], commit+":"), Line: n, Text: text})
	}
	return res, nil
}

// pathspecs limits a search to a directory, and to files by their name at any depth.
func pathspecs(dir, files string) []string {
	switch {
	case files == "" && dir == "":
		return nil
	case files == "":
		return []string{dir}
	}
	glob := "**/" + files
	if dir != "" {
		glob = dir + "/" + glob
	}
	return []string{":(glob)" + glob}
}

// grep runs git grep at a commit. ok is false when git couldn't read the pattern; no match is no
// error.
func grep(ctx context.Context, clone, commit, mode, pattern string, paths []string) (out string, ok bool, err error) {
	args := []string{"grep", "-n", "-I", "-z", "--no-color", mode, "-i", "-e", pattern, commit}
	if len(paths) > 0 {
		args = append(append(args, "--"), paths...)
	}
	out, err = gitx.Output(ctx, clone, "", args...)
	if err == nil {
		return out, true, nil
	}
	if ctx.Err() != nil {
		return "", false, core.Invalid("The search took too long; search a directory, or for something rarer.")
	}
	// git grep exits with 1 and says nothing when nothing matches, and with more and a message
	// when it can't read the pattern.
	if strings.HasSuffix(strings.TrimSpace(err.Error()), "exit status 1:") {
		return "", true, nil
	}
	return "", false, nil
}
