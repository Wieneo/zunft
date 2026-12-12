// Package indexer is the Indexer's work (D77, D81, D93): the repositories' summaries, the sweep
// that starts its runs and what they submit (summaries.go), and recording what a summary reported
// once it is done: in the service catalog, the services whose evidence holds at the summarised
// commit, and the links between repositories that build and deploy the same image; in relations,
// the connections and references whose file and line hold.
package indexer

import (
	"context"
	"log/slog"
	"strings"

	"zunft/internal/catalog"
	"zunft/internal/quote"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

type CatalogRecorder struct {
	Summaries *Service
	Runs      *runs.Service
	Catalog   *catalog.Catalog
	Links     *relations.Service
	Cache     *repocache.Cache
	Log       *slog.Logger
}

// The most of a file read to check a connection's line.
const maxConnectionFile = 4 << 20

// Record applies an Indexer run's services to the catalog. A service is kept when one of its
// evidence files exists at the commit; its facts are used at once (origin agent). A run without
// a finished summary changes nothing.
func (rec *CatalogRecorder) Record(ctx context.Context, run runs.Run) error {
	sum, err := rec.Summaries.SummaryOfRun(ctx, run.ID)
	if err != nil || sum.Status != "done" || sum.Fields == nil {
		return nil
	}
	repo, err := rec.Runs.Repo(ctx, run.RepoID)
	if err != nil {
		return err
	}
	dir, err := rec.Cache.Fresh(ctx, repocache.Repo{ID: repo.ID, Remote: repo.Remote, DefaultBranch: repo.DefaultBranch})
	if err != nil {
		return err
	}
	exists := func(p string) bool {
		_, err := repocache.ReadFile(ctx, dir, sum.Commit, p, 1)
		return err == nil
	}

	var found []catalog.Found
	deployed := map[string]bool{} // services of this pass with workloads
	images := map[string][]string{}
	dropped := 0
	for _, sv := range sum.Fields.Services {
		name := catalog.Name(sv.Name)
		if name == "" {
			continue
		}
		ev := ""
		for _, p := range sv.Evidence {
			if exists(p) {
				ev = p
				break
			}
		}
		if ev == "" {
			dropped++
			continue
		}
		add := func(kind, value string) {
			if value != "" {
				found = append(found, catalog.Found{Service: name, Kind: kind, Value: value, Agent: true, Path: ev, Rule: "indexer"})
			}
		}
		add("repo", repo.Name)
		for _, w := range sv.Workloads {
			if w = catalog.Workload(w); w != "" {
				add("workload", w)
				deployed[name] = true
			}
		}
		for _, img := range sv.Images {
			if img = catalog.ImageName(img); img != "" {
				add("image", img)
				images[name] = append(images[name], img)
			}
		}
		for _, c := range sv.Charts {
			add("chart", c)
		}
		for _, o := range sv.Owners {
			add("owner", o)
		}
		for _, d := range sv.DependsOn {
			if d = catalog.Name(d); d != "" && d != name {
				add("depends_on", d)
			}
		}
		for _, a := range sv.AlertRules {
			add("alert_rule", a)
		}
	}

	// One repository builds an image, another deploys it: the deployed service is also the
	// building repository's. Matched on the images as the Indexer reported them, tag left out.
	links, err := rec.links(ctx, repo.Name, images, deployed)
	if err != nil {
		return err
	}
	found = append(found, links...)

	added, removed, err := rec.Catalog.Apply(ctx, repo.ID, sum.Commit, found)
	if err != nil {
		return err
	}
	rec.Log.Info("catalog: from the summary", "repo", repo.Name, "commit", sum.Commit[:min(8, len(sum.Commit))],
		"services", len(sum.Fields.Services)-dropped, "dropped", dropped, "added", added, "removed", removed)
	if rec.Links == nil {
		return nil
	}
	return rec.connections(ctx, repo, sum, dir)
}

// connections stores the connections and references the summary reports that Zunft finds in the
// file at the commit (D93): by the quote, on the line nearest the one cited where it is, and that
// line as it reads there. One whose quote isn't in the file is left out. Summaries from before
// quotes are checked by the line alone. The services just applied are known by then, so a
// connection to one of them is placed.
func (rec *CatalogRecorder) connections(ctx context.Context, repo runs.Repo, sum RepoSummary, dir string) error {
	files := map[string][]string{}
	find := func(path string, line int, q string) (int, string, bool) {
		lines, ok := files[path]
		if !ok {
			b, err := repocache.ReadFile(ctx, dir, sum.Commit, path, maxConnectionFile)
			if err == nil {
				lines = strings.Split(string(b), "\n")
			}
			files[path] = lines
		}
		if q != "" {
			line = quote.Locate(lines, line, q)
		}
		if line < 1 || line > len(lines) {
			return 0, "", false
		}
		text := strings.TrimSpace(lines[line-1])
		if r := []rune(text); len(r) > 300 {
			text = string(r[:300]) + "…"
		}
		return line, text, true
	}
	var found []relations.Found
	dropped := 0
	for _, c := range sum.Fields.Connections {
		line, text, ok := find(c.Path, int(c.Line), c.Quote)
		if !ok {
			dropped++
			continue
		}
		found = append(found, relations.Found{To: c.To, Kind: c.Kind, Path: c.Path, Line: line, Excerpt: text, Quote: c.Quote, Note: c.Note})
	}
	for _, r := range sum.Fields.Unmatched {
		line, text, ok := find(r.Path, int(r.Line), r.Reference)
		if !ok {
			dropped++
			continue
		}
		found = append(found, relations.Found{Reference: r.Reference, External: r.External, Kind: r.Kind, Path: r.Path, Line: line, Excerpt: text, Quote: r.Reference})
	}
	placed, unmatched, err := rec.Links.RecordConnections(ctx, repo.ID, sum.ID, sum.Commit, found)
	if err != nil {
		return err
	}
	rec.Log.Info("relations: from the summary", "repo", repo.Name, "commit", sum.Commit[:min(8, len(sum.Commit))],
		"placed", placed, "unmatched", unmatched, "dropped", dropped)
	return nil
}

func (rec *CatalogRecorder) links(ctx context.Context, repo string, images map[string][]string, deployed map[string]bool) ([]catalog.Found, error) {
	if len(images) == 0 {
		return nil, nil
	}
	services, err := rec.Catalog.List(ctx)
	if err != nil {
		return nil, err
	}
	type other struct {
		service, repo string
		deployed      bool
	}
	byImage := map[string][]other{}
	for _, s := range services {
		has := false
		for _, f := range s.Facts {
			if f.Kind == "workload" && f.Status == "active" {
				has = true
			}
		}
		for _, f := range s.Facts {
			if f.Kind == "image" && f.Status == "active" && f.Repo != "" && f.Repo != repo {
				byImage[f.Value] = append(byImage[f.Value], other{service: s.Name, repo: f.Repo, deployed: has})
			}
		}
	}
	var out []catalog.Found
	for name, imgs := range images {
		for _, img := range imgs {
			for _, o := range byImage[img] {
				if deployed[name] {
					out = append(out, catalog.Found{Service: name, Kind: "repo", Value: o.repo, Agent: true, Rule: "same-image"})
				}
				if o.deployed {
					out = append(out, catalog.Found{Service: o.service, Kind: "repo", Value: repo, Agent: true, Rule: "same-image"})
				}
			}
		}
	}
	return out, nil
}
