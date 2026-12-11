package runner

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What a fetch sandbox sends back (D99): everything its command wrote or changed under the home
// directory, as a gzipped tar. Entries under the repository's checkout are named repo/<path>,
// the others home/<path>, so the run puts them in its own checkout and home directory wherever
// those are. Zunft doesn't know what the files are: module caches, node_modules, a virtualenv,
// updated lock files all travel the same way.

// fileState is what tells whether the command changed a file.
type fileState struct {
	size int64
	mod  time.Time
	mode fs.FileMode
}

// snapshot records every file under root before the command runs, by its path relative to root.
func snapshot(root string) (map[string]fileState, error) {
	out := map[string]fileState{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[rel] = fileState{size: info.Size(), mod: info.ModTime(), mode: info.Mode()}
		return nil
	})
	return out, err
}

// writeChanges writes what's new or changed under home since before, as a gzipped tar, and
// returns how many entries it wrote. Only directories, regular files and symbolic links travel.
func writeChanges(w io.Writer, home, repo string, before map[string]fileState) (int, error) {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	n := 0
	err := filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return nil // a directory the command made unreadable: nothing to send from it
			}
			return err
		}
		if p == home || p == repo {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(home, p)
		if was, ok := before[rel]; ok && was.size == info.Size() && was.mod.Equal(info.ModTime()) && was.mode == info.Mode() {
			return nil // unchanged; a directory is still walked into
		}
		name := "home/" + filepath.ToSlash(rel)
		if r, err := filepath.Rel(repo, p); err == nil && !strings.HasPrefix(r, "..") {
			name = "repo/" + filepath.ToSlash(r)
		}
		var link string
		switch {
		case info.Mode().IsDir():
			name += "/"
		case info.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(p); err != nil {
				return err
			}
		case !info.Mode().IsRegular():
			return nil // sockets, pipes and devices stay
		}
		h, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		h.Name, h.Uname, h.Gname, h.Uid, h.Gid = name, "", "", 0, 0
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		n++
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.CopyN(tw, f, info.Size())
		return err
	})
	if err != nil {
		return n, err
	}
	if err := tw.Close(); err != nil {
		return n, err
	}
	return n, gz.Close()
}

// unpack puts a fetch's result into the run: repo/ entries into the checkout, home/ entries into
// the home directory. It refuses what could reach beyond them or change what Zunft relies on: a
// name that climbs out, the checkout's .git, anything under protect (the run's own directory,
// with the harness's configuration and data), and writing through a symbolic link. Links are
// made last, so no entry can go through one the archive made.
func unpack(r io.Reader, home, repo string, protect []string) (unpacked, error) {
	var u unpacked
	n, err := u.unpack(r, home, repo, protect)
	u.entries = n
	return u, err
}

// unpacked is what an unpacking wrote: how many entries, and the checkout's files among them, as
// paths relative to it.
type unpacked struct {
	entries   int
	repoFiles []string
}

func (u *unpacked) unpack(r io.Reader, home, repo string, protect []string) (int, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return 0, err
	}
	tr := tar.NewReader(gz)
	type pending struct {
		path string
		mode fs.FileMode
	}
	var dirs, links []pending
	var linkTargets []string
	// Directories made writable to write into them; their modes come back at the end.
	opened := map[string]fs.FileMode{}
	defer func() {
		for p, m := range opened {
			_ = os.Chmod(p, m)
		}
	}()
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return n, err
		}
		root, target, err := entryTarget(h.Name, home, repo, protect)
		if err != nil {
			return n, err
		}
		if err := noLinks(root, target); err != nil {
			return n, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := makeDirs(target, opened); err != nil {
				return n, err
			}
			dirs = append(dirs, pending{target, fs.FileMode(h.Mode).Perm()})
		case tar.TypeReg:
			if err := makeDirs(filepath.Dir(target), opened); err != nil {
				return n, err
			}
			if err := writeFile(target, tr, fs.FileMode(h.Mode).Perm(), h.ModTime); err != nil {
				return n, err
			}
			u.addRepoFile(root, repo, target)
		case tar.TypeSymlink:
			links = append(links, pending{path: target})
			linkTargets = append(linkTargets, h.Linkname)
			u.addRepoFile(root, repo, target)
		default:
			continue // nothing else travels
		}
		n++
	}
	for i, l := range links {
		if err := makeDirs(filepath.Dir(l.path), opened); err != nil {
			return n, err
		}
		if fi, err := os.Lstat(l.path); err == nil {
			if fi.IsDir() {
				if err := os.RemoveAll(l.path); err != nil {
					return n, err
				}
			} else if err := os.Remove(l.path); err != nil {
				return n, err
			}
		}
		if err := os.Symlink(linkTargets[i], l.path); err != nil {
			return n, err
		}
	}
	// Directories' own modes last, deepest first, so read-only ones were writable while filled.
	slices.SortFunc(dirs, func(a, b pending) int { return len(b.path) - len(a.path) })
	for _, d := range dirs {
		delete(opened, d.path)
		if err := os.Chmod(d.path, d.mode|0o500); err != nil {
			return n, err
		}
	}
	return n, nil
}

// entryTarget maps an archive name to where it goes, and checks that it stays where it may.
func entryTarget(name, home, repo string, protect []string) (root, target string, err error) {
	clean := path.Clean(strings.TrimPrefix(name, "./"))
	first, rest, _ := strings.Cut(clean, "/")
	if rest == "" || rest == "." || path.IsAbs(clean) || rest == ".." || strings.HasPrefix(rest, "../") {
		return "", "", fmt.Errorf("refused %q: not a path inside the checkout or the home directory", name)
	}
	switch first {
	case "repo":
		if rest == ".git" || strings.HasPrefix(rest, ".git/") {
			return "", "", fmt.Errorf("refused %q: the checkout's .git stays as it is", name)
		}
		return repo, filepath.Join(repo, filepath.FromSlash(rest)), nil
	case "home":
		target = filepath.Join(home, filepath.FromSlash(rest))
		for _, p := range protect {
			if inside(target, p) || inside(p, target) {
				return "", "", fmt.Errorf("refused %q: Zunft's own files for the run stay as they are", name)
			}
		}
		return home, target, nil
	}
	return "", "", fmt.Errorf("refused %q: entries start with repo/ or home/", name)
}

// inside reports whether p is dir or inside it.
func inside(p, dir string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
}

// noLinks refuses a target that an existing symbolic link between root and it would redirect.
func noLinks(root, target string) error {
	rel, err := filepath.Rel(root, filepath.Dir(target))
	if err != nil || rel == "." {
		return err
	}
	p := root
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refused %s: it would be written through the link %s", target, p)
		}
	}
	return nil
}

// makeDirs makes dir and its parents; an existing one that isn't writable is made writable
// until the end.
func makeDirs(dir string, opened map[string]fs.FileMode) error {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := makeDirs(filepath.Dir(dir), opened); err != nil {
			return err
		}
		return os.Mkdir(dir, 0o755)
	case err != nil:
		return err
	case !fi.IsDir():
		if err := os.Remove(dir); err != nil {
			return err
		}
		return os.Mkdir(dir, 0o755)
	case fi.Mode().Perm()&0o200 == 0:
		if _, ok := opened[dir]; !ok {
			opened[dir] = fi.Mode().Perm()
		}
		return os.Chmod(dir, fi.Mode().Perm()|0o700)
	}
	return nil
}

// writeFile replaces whatever is at p with a file holding r's content.
func writeFile(p string, r io.Reader, mode fs.FileMode, mod time.Time) error {
	if fi, err := os.Lstat(p); err == nil {
		if fi.IsDir() {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		} else if err := os.Remove(p); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(p, mode); err != nil {
		return err
	}
	return os.Chtimes(p, mod, mod)
}

func (u *unpacked) addRepoFile(root, repo, target string) {
	if root != repo {
		return
	}
	if rel, err := filepath.Rel(repo, target); err == nil {
		u.repoFiles = append(u.repoFiles, filepath.ToSlash(rel))
	}
}
