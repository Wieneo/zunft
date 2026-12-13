// Package architect is the Architect's work (D103): the designs engineers ask for, what its runs
// submit and the decisions on them (designs.go), and checking a design once its run ended: each
// piece of evidence is kept only where Zunft finds its quote in the file, at the newest commit of
// the repository's default branch, so an engineer sees what each option rests on.
package architect

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"zunft/internal/quote"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// The most of a file Zunft reads to find a quote in it.
const maxFile = 2 << 20

type Recorder struct {
	Designs *Service
	Cache   *repocache.Cache
	Log     *slog.Logger
}

// Record checks an ended Architect run's design and lets it wait for an engineer; a run without
// a design leaves the design failed.
func (r *Recorder) Record(ctx context.Context, run runs.Run) error {
	tc, err := r.Designs.DesignRunEnded(ctx, run)
	if err != nil || tc == nil {
		return err
	}
	type checkout struct {
		dir, commit string
		files       map[string][]string
	}
	repos := map[string]*checkout{}
	lines := func(name, path string) []string {
		c, ok := repos[name]
		if !ok {
			c = &checkout{files: map[string][]string{}}
			repos[name] = c
			if repo, ok := tc.Repos[name]; ok && r.Cache != nil {
				dir, err := r.Cache.Fresh(ctx, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
				if err != nil {
					r.Log.Warn("architect: the repository's cache", "repo", name, "err", err)
				} else {
					c.dir, c.commit = dir, "refs/heads/"+repo.DefaultBranch
				}
			}
		}
		if c.dir == "" {
			return nil
		}
		if l, ok := c.files[path]; ok {
			return l
		}
		var l []string
		if b, err := repocache.ReadFile(ctx, c.dir, c.commit, path, maxFile); err == nil {
			l = strings.Split(string(b), "\n")
		}
		c.files[path] = l
		return l
	}
	names := slices.Sorted(maps.Keys(tc.Repos))
	options := tc.Version.Options
	for i := range options {
		for j := range options[i].Evidence {
			e := &options[i].Evidence[j]
			found := false
			for _, at := range places(e.Repo, e.Path, names) {
				ls := lines(at.repo, at.path)
				if n := quote.Locate(ls, e.Line, e.Quote); n > 0 {
					found, e.Repo, e.Path, e.Line, e.Excerpt = true, at.repo, at.path, n, excerpt(ls[n-1])
					break
				}
			}
			e.Found = &found
		}
	}
	return r.Designs.ProposeDesign(ctx, tc.Version.ID, options)
}

// place is a file in a repository.
type place struct{ repo, path string }

// places are where to look for a quote: at the path as given; without the repository's name in
// front of it, which agents sometimes add; and, where the path starts with the name of another
// repository the design may name, in that repository. The first place that has the quote counts.
func places(repo, path string, repos []string) []place {
	out := []place{{repo, path}}
	add := func(p place) {
		if p.path != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, name := range append([]string{repo}, repos...) {
		for _, prefix := range []string{name, name[strings.LastIndex(name, "/")+1:]} {
			if rest, ok := strings.CutPrefix(path, prefix+"/"); ok {
				add(place{name, rest})
			}
		}
	}
	return out
}

func excerpt(line string) string {
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return line
}
