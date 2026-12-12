// Package architect is the Architect's work (D103): the designs engineers ask for, what its runs
// submit and the decisions on them (designs.go), and checking a design once its run ended: each
// piece of evidence is kept only where Zunft finds its quote in the file, at the newest commit of
// the repository's default branch, so an engineer sees what each option rests on.
package architect

import (
	"context"
	"log/slog"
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
	options := tc.Version.Options
	for i := range options {
		for j := range options[i].Evidence {
			e := &options[i].Evidence[j]
			found := false
			ls := lines(e.Repo, e.Path)
			if n := quote.Locate(ls, e.Line, e.Quote); n > 0 {
				found, e.Line, e.Excerpt = true, n, excerpt(ls[n-1])
			}
			e.Found = &found
		}
	}
	return r.Designs.ProposeDesign(ctx, tc.Version.ID, options)
}

func excerpt(line string) string {
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return line
}
