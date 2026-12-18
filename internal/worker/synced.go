package worker

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"zunft/internal/codeprint"
	"zunft/internal/engineer"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// Synced is what Zunft does after the worker fetched a repository. After every fetch it looks
// for the changes it pushed as branches that someone merged since (D111). When the default
// branch moved since the last pass, it keeps what is read off the code without an agent: the
// guideline files for briefings, the Go module and the Python packages the repository is and
// requires (D87, D89), and the code fingerprint for the egress check. (The catalog and the
// findings come from agents, D81.) Each head is done once per Zunft version, by the worker that
// fetched it first.
type Synced struct {
	Runs     *runs.Service
	Engineer *engineer.Service
	Links    *relations.Service
	Prints   *codeprint.Store
	Cache    *repocache.Cache
	// Version is Zunft's: a new one does every head again.
	Version string
	Log     *slog.Logger
}

// onDefault says whether what a pushed commit brings is on its repository's default branch, as
// the repo cache has it: the commit itself, or its changes after a squash or a rebase.
func (s *Synced) onDefault(ctx context.Context, l engineer.Landing) bool {
	return repocache.Landed(ctx, s.Cache.Path(l.RepoID), l.DefaultBranch, l.Commit)
}

// After is the worker's AfterSync.
func (s *Synced) After(ctx context.Context, r runs.Repo, head string) {
	// After every fetch, whether the default branch moved or not: the changes pushed here as
	// branches that someone merged since (D111). Their tasks waited for that.
	if n, err := s.Engineer.SeeMerges(ctx, r.ID, s.onDefault); err != nil {
		s.Log.Warn("pushed changes: look for merges", "repo", r.Name, "err", err)
	} else if n > 0 {
		s.Log.Info("pushed changes: merged", "repo", r.Name, "changes", n)
	}
	key := head + " " + s.Version
	if mine, err := s.Runs.ClaimAnalysis(ctx, r.ID, key); err != nil || !mine {
		return
	}
	done := false
	defer func() {
		if !done { // try again after the next fetch
			_ = s.Runs.ResetAnalysis(context.WithoutCancel(ctx), r.ID, key)
		}
	}()
	// The guideline files, for briefings.
	var docs []runs.Doc
	for _, p := range runs.DocFiles {
		if b, err := repocache.ReadFile(ctx, s.Cache.Path(r.ID), head, p, runs.DocLimit); err == nil {
			docs = append(docs, runs.Doc{Path: p, Content: strings.ToValidUTF8(string(b), "")})
		}
	}
	if err := s.Runs.StoreDocs(ctx, r.ID, head, docs); err != nil {
		s.Log.Warn("repo docs: store", "repo", r.Name, "err", err)
	}
	// The Go module it is and those it requires: repositories that use others as libraries
	// (D87). Without a go.mod, neither.
	gomod, _ := repocache.ReadFile(ctx, s.Cache.Path(r.ID), head, "go.mod", 1<<20)
	if err := s.Links.RecordGoModule(ctx, r.ID, gomod); err != nil {
		s.Log.Warn("go module: store", "repo", r.Name, "err", err)
	}
	// The Python packages it is and those it requires (D89): pyproject.toml, setup.cfg,
	// setup.py and requirements files, at most 50.
	py := map[string][]byte{}
	if paths, err := repocache.Files(ctx, s.Cache.Path(r.ID), head); err == nil {
		for _, p := range paths {
			if len(py) == 50 {
				break
			}
			if relations.PythonFile(p) {
				if b, err := repocache.ReadFile(ctx, s.Cache.Path(r.ID), head, p, 256<<10); err == nil {
					py[p] = b
				}
			}
		}
	}
	if err := s.Links.RecordPython(ctx, r.ID, py); err != nil {
		s.Log.Warn("python packages: store", "repo", r.Name, "err", err)
	}
	// The fingerprint for the code check of outbound text.
	if built, err := s.Prints.Commit(ctx, r.ID); err == nil && built != head {
		start := time.Now()
		hs, err := codeprint.Build(ctx, s.Cache.Path(r.ID), head)
		if err == nil {
			err = s.Prints.Save(ctx, r.ID, head, hs)
		}
		if err != nil {
			s.Log.Warn("code print: build", "repo", r.Name, "err", err)
		} else {
			s.Log.Info("code print: built", "repo", r.Name, "shingles", len(hs), "took", time.Since(start).Round(time.Millisecond))
		}
	}
	done = true
}
