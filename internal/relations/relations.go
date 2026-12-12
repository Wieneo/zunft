// Package relations shows how the team's repositories hang together (D87): which calls which,
// which uses which as a library, and which deploys which, across every git server. The Indexer
// reports the connections it reads, to the repositories and services this package lists in its
// briefing, with the file and line (D93); more links are worked out when they're read, from the
// service catalog, the Go modules repositories require and the cluster addresses their summaries
// name. Engineers add the rest, hide wrong ones, and answer the references nothing matched.
package relations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/mod/modfile"

	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// Link is one relation from one repository to another: From calls To, uses it as a library, or
// deploys what To builds.
type Link struct {
	From     uuid.UUID      `json:"from"`
	To       uuid.UUID      `json:"to"`
	Kind     string         `json:"kind" enum:"calls,library,deploys"`
	Status   string         `json:"status" enum:"active,unconfirmed,hidden" doc:"unconfirmed: only guesses no engineer checked found it; hidden: an engineer hid it"`
	Evidence []LinkEvidence `json:"evidence"`
}

// LinkEvidence is one way a link was found.
type LinkEvidence struct {
	Origin      string     `json:"origin" enum:"agent,rule,guess,human" doc:"agent: the Indexer; rule: a fixed rule; guess: a guess; human: an engineer"`
	Note        string     `json:"note" doc:"What was found"`
	Repo        string     `json:"repo" doc:"The repository it was seen in; empty for an engineer's"`
	Path        string     `json:"path"`
	Line        int        `json:"line,omitempty"`
	Excerpt     string     `json:"excerpt,omitempty" doc:"The line as Zunft read it at the commit"`
	Quote       string     `json:"quote,omitempty" doc:"The part of the line that names the other repository, as the Indexer quoted it"`
	Commit      string     `json:"commit"`
	Unconfirmed bool       `json:"unconfirmed"`
	FactID      *uuid.UUID `json:"factId,omitempty" doc:"The catalog fact that waits for a decision"`
	LinkID      *uuid.UUID `json:"linkId,omitempty" doc:"An engineer's link or hiding, to undo"`
	Hiding      bool       `json:"hiding,omitempty" doc:"An engineer hid the link: removing LinkID shows it again"`
}

// RepoGraph is every link between active repositories, hidden ones left out.
type RepoGraph struct {
	Links []Link `json:"links"`
}

// RepoLinks is what one repository's page shows: its links, hidden ones too, and the references
// the Indexer read that match nothing yet.
type RepoLinks struct {
	Links    []Link         `json:"links"`
	Unknown  []Reference    `json:"unknown" doc:"References the Indexer read that could be ours but match no repository or service, and no engineer answered"`
	Outside  []Reference    `json:"outside" doc:"References the Indexer read as not the team's own"`
	External []NotOursEntry `json:"external" doc:"References an engineer marked as not one of our repositories"`
}

// Reference is a reference to another repository or service the Indexer read but couldn't match
// (D93), as written, with the file and line Zunft checked.
type Reference struct {
	Reference string `json:"reference"`
	Kind      string `json:"kind" enum:"calls,library,deploys"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Excerpt   string `json:"excerpt"`
	Quote     string `json:"quote" doc:"The part of the line the reference is"`
	Commit    string `json:"commit"`
}

// NotOursEntry is a reference an engineer marked as not ours.
type NotOursEntry struct {
	ID   uuid.UUID `json:"id"`
	Uses string    `json:"uses" doc:"The reference"`
}

var Kinds = []string{"calls", "library", "deploys"}

type Service struct {
	pool    *pgxpool.Pool
	q       *dbq.Queries
	catalog *catalog.Catalog
	runs    *runs.Service
}

func New(pool *pgxpool.Pool, cat *catalog.Catalog, runSvc *runs.Service) *Service {
	return &Service{pool: pool, q: dbq.New(pool), catalog: cat, runs: runSvc}
}

// Graph returns every visible link.
func (s *Service) Graph(ctx context.Context) (RepoGraph, error) {
	w, err := s.compute(ctx)
	if err != nil {
		return RepoGraph{}, err
	}
	out := RepoGraph{Links: []Link{}}
	for _, l := range w.links {
		if l.Status != "hidden" {
			out.Links = append(out.Links, l)
		}
	}
	return out, nil
}

// ForRepo returns one repository's links and what its summary names that isn't linked.
func (s *Service) ForRepo(ctx context.Context, id uuid.UUID) (RepoLinks, error) {
	w, err := s.compute(ctx)
	if err != nil {
		return RepoLinks{}, err
	}
	if _, ok := w.repos[id]; !ok {
		return RepoLinks{}, core.ErrNotFound
	}
	out := RepoLinks{Links: []Link{}, Unknown: w.unknown[id], Outside: w.outside[id], External: w.external[id]}
	for _, l := range w.links {
		if l.From == id || l.To == id {
			out.Links = append(out.Links, l)
		}
	}
	if out.Unknown == nil {
		out.Unknown = []Reference{}
	}
	if out.Outside == nil {
		out.Outside = []Reference{}
	}
	if out.External == nil {
		out.External = []NotOursEntry{}
	}
	return out, nil
}

// Briefing lists a repository's neighbours for an agent's briefing, one line each with the
// neighbour's purpose, in the order that matters to the agent: for the Auditor what deploys it
// first, then what it deploys, calls and uses (where problems may be handled instead); for QA what
// calls or uses it first (what a change can break). Hidden links are left out; at most 20 lines.
func (s *Service) Briefing(ctx context.Context, repo uuid.UUID, role string) (string, error) {
	w, err := s.compute(ctx)
	if err != nil {
		return "", err
	}
	type line struct {
		order int
		name  string
		text  string
	}
	var lines []line
	for _, l := range w.links {
		if l.Status == "hidden" || (l.From != repo && l.To != repo) {
			continue
		}
		out := l.From == repo
		other := w.repos[l.To]
		if !out {
			other = w.repos[l.From]
		}
		var order int
		var text string
		switch {
		case !out && l.Kind == "deploys":
			order, text = 0, other.Name+" deploys this repository"
		case out && l.Kind == "deploys":
			order, text = 1, "This repository deploys "+other.Name
		case out && l.Kind == "calls":
			order, text = 2, "This repository calls "+other.Name
		case out && l.Kind == "library":
			order, text = 3, "This repository uses "+other.Name+" as a library"
		case l.Kind == "calls":
			order, text = 4, other.Name+" calls this repository"
		default:
			order, text = 5, other.Name+" uses this repository as a library"
		}
		if role == runs.RoleQA {
			// Callers and users first, then the rest in the same order.
			order = (order + 2) % 6
		}
		if l.Status == "unconfirmed" {
			text += " (unconfirmed)"
		}
		if p := strings.Join(strings.Fields(w.purpose[other.ID]), " "); p != "" {
			if r := []rune(p); len(r) > 200 {
				p = string(r[:200]) + "…"
			}
			text += ": " + p
		}
		lines = append(lines, line{order, other.Name, text})
	}
	slices.SortFunc(lines, func(a, b line) int { return cmp.Or(a.order-b.order, strings.Compare(a.name, b.name)) })
	var b strings.Builder
	for i, l := range lines {
		if i == 20 {
			fmt.Fprintf(&b, "- … and %d more.\n", len(lines)-20)
			break
		}
		b.WriteString("- " + l.text + "\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// world is everything compute worked out.
type world struct {
	repos    map[uuid.UUID]runs.Repo
	purpose  map[uuid.UUID]string
	links    []Link
	unknown  map[uuid.UUID][]Reference
	outside  map[uuid.UUID][]Reference
	external map[uuid.UUID][]NotOursEntry
}

type key struct {
	from, to uuid.UUID
	kind     string
}

// dnsName finds Kubernetes service addresses in text: name.namespace.svc, with or without
// .cluster.local.
var dnsName = regexp.MustCompile(`\b([a-z0-9](?:[-a-z0-9]*[a-z0-9])?)\.([a-z0-9](?:[-a-z0-9]*[a-z0-9])?)\.svc\b`)

func (s *Service) compute(ctx context.Context) (world, error) {
	w := world{repos: map[uuid.UUID]runs.Repo{}, purpose: map[uuid.UUID]string{}, unknown: map[uuid.UUID][]Reference{}, outside: map[uuid.UUID][]Reference{}, external: map[uuid.UUID][]NotOursEntry{}}
	all, err := s.runs.ListRepos(ctx)
	if err != nil {
		return w, err
	}
	byName := map[string]uuid.UUID{}
	for _, r := range all {
		if r.ArchivedAt == nil {
			w.repos[r.ID] = r
			byName[r.Name] = r.ID
		}
	}
	services, err := s.catalog.List(ctx)
	if err != nil {
		return w, err
	}
	rows, err := s.q.ListRepoLinks(ctx)
	if err != nil {
		return w, err
	}
	mods, err := s.q.ListRepoGoModules(ctx)
	if err != nil {
		return w, err
	}
	pyRows, err := s.q.ListRepoPython(ctx)
	if err != nil {
		return w, err
	}
	conns, err := s.q.ListRepoConnections(ctx)
	if err != nil {
		return w, err
	}
	sums, err := s.runs.SummaryOverview(ctx)
	if err != nil {
		return w, err
	}
	for id, b := range sums {
		if b.Fields != nil {
			w.purpose[id] = b.Fields.Purpose
		}
	}

	acc := map[key]*Link{}
	add := func(from, to uuid.UUID, kind string, ev LinkEvidence) {
		if from == to || from == uuid.Nil || to == uuid.Nil {
			return
		}
		if _, ok := w.repos[from]; !ok {
			return
		}
		if _, ok := w.repos[to]; !ok {
			return
		}
		k := key{from, to, kind}
		l := acc[k]
		if l == nil {
			l = &Link{From: from, To: to, Kind: kind, Status: "unconfirmed"}
			acc[k] = l
		}
		l.Evidence = append(l.Evidence, ev)
		if !ev.Unconfirmed {
			l.Status = "active"
		}
	}
	fromFact := func(f catalog.Fact, note string) LinkEvidence {
		ev := LinkEvidence{Origin: f.Origin, Note: note, Repo: f.Repo, Path: f.Path, Commit: f.Commit, Unconfirmed: f.Status == "unconfirmed"}
		if ev.Unconfirmed {
			id := f.ID
			ev.FactID = &id
		}
		return ev
	}

	// The catalog: a service's code is in the repositories its repo facts name, except those that
	// only deploy it; where it's deployed is where its workloads and charts were seen.
	byService := map[string]catalog.Service{}
	for _, svc := range services {
		byService[svc.Name] = svc
	}
	deployers := func(svc catalog.Service) map[uuid.UUID]catalog.Fact {
		out := map[uuid.UUID]catalog.Fact{}
		for _, f := range svc.Facts {
			if (f.Kind == "workload" || f.Kind == "chart") && f.Repo != "" {
				if id, ok := byName[f.Repo]; ok {
					// The fact named in the note: a workload before a chart, one with a namespace first.
					if prev, seen := out[id]; !seen || better(f, prev) {
						out[id] = f
					}
				}
			}
		}
		return out
	}
	code := func(svc catalog.Service) map[uuid.UUID]catalog.Fact {
		dep := deployers(svc)
		all, only := map[uuid.UUID]catalog.Fact{}, map[uuid.UUID]catalog.Fact{}
		for _, f := range svc.Facts {
			if f.Kind != "repo" {
				continue
			}
			if id, ok := byName[f.Value]; ok {
				all[id] = f
				if _, deploys := dep[id]; !deploys {
					only[id] = f
				}
			}
		}
		if len(only) > 0 {
			return only
		}
		return all
	}
	for _, svc := range services {
		homes := code(svc)
		for d, wf := range deployers(svc) {
			for c, rf := range homes {
				note := fmt.Sprintf("Deploys %s as %s", svc.Name, wf.Value)
				if wf.Kind == "chart" {
					note = fmt.Sprintf("Deploys %s with the chart %s", svc.Name, wf.Value)
				}
				ev := fromFact(wf, note)
				if rf.Status == "unconfirmed" {
					// The repository was only guessed: that's the fact to decide.
					ev.Unconfirmed, ev.FactID = true, &rf.ID
				}
				add(d, c, "deploys", ev)
			}
		}
		for _, f := range svc.Facts {
			if f.Kind != "depends_on" {
				continue
			}
			target, ok := byService[f.Value]
			if !ok {
				continue
			}
			from := map[uuid.UUID]catalog.Fact{}
			if id, ok := byName[f.Repo]; ok {
				from[id] = f
			} else {
				from = homes
			}
			for a := range from {
				for b := range code(target) {
					add(a, b, "calls", fromFact(f, fmt.Sprintf("%s calls %s", svc.Name, target.Name)))
				}
			}
		}
	}

	// What the Indexer read (D93): a connection to a repository, or to a service, which is in the
	// repositories with its code. References it couldn't match wait for an answer.
	var refs []dbq.RepoConnection
	for _, c := range conns {
		ev := LinkEvidence{Origin: "agent", Note: c.Note, Repo: w.repos[c.RepoID].Name, Path: c.Path, Line: int(c.Line), Excerpt: c.Excerpt, Quote: c.Quote, Commit: c.CommitSha}
		switch {
		case c.ToRepo != nil:
			add(c.RepoID, *c.ToRepo, c.Kind, ev)
		case c.ToService != "":
			if svc, ok := byService[c.ToService]; ok {
				if ev.Note == "" {
					ev.Note = "Names the service " + svc.Name
				}
				for to := range code(svc) {
					add(c.RepoID, to, c.Kind, ev)
				}
			}
		default:
			refs = append(refs, c)
		}
	}

	// Go modules: a repository whose go.mod requires another repository's module uses it as a
	// library.
	for _, a := range mods {
		for _, req := range a.GoRequires {
			for _, b := range mods {
				if b.ID == a.ID || b.GoModule == "" {
					continue
				}
				if req == b.GoModule || strings.HasPrefix(req, b.GoModule+"/") {
					add(a.ID, b.ID, "library", LinkEvidence{Origin: "rule", Note: "go.mod requires " + req, Repo: a.Name, Path: "go.mod", Commit: a.HeadSha})
				}
			}
		}
	}

	// Python: a repository that requires another repository's package uses it as a library (D89).
	py := make([]Python, len(pyRows))
	owners := map[string][]int{}
	for i, r := range pyRows {
		_ = json.Unmarshal(r.Python, &py[i])
		for _, p := range py[i].Packages {
			owners[p] = append(owners[p], i)
		}
	}
	for i, a := range pyRows {
		for _, req := range py[i].Requires {
			for _, j := range owners[req.Name] {
				add(a.ID, pyRows[j].ID, "library", LinkEvidence{Origin: "rule", Note: "Requires the Python package " + req.Name, Repo: a.Name, Path: req.Path, Commit: a.HeadSha})
			}
		}
	}

	// Cluster addresses in what a summary says the repository uses: name.namespace.svc is the
	// service with the workload namespace/…/name.
	byWorkload := map[string][]catalog.Service{}
	for _, svc := range services {
		for _, f := range svc.Facts {
			if f.Kind == "workload" {
				if parts := strings.Split(f.Value, "/"); len(parts) == 3 {
					k := parts[0] + "/" + parts[2]
					byWorkload[k] = append(byWorkload[k], svc)
				}
			}
		}
	}
	for id, b := range sums {
		if b.Fields == nil {
			continue
		}
		for _, u := range b.Fields.Uses {
			for _, m := range dnsName.FindAllStringSubmatch(strings.ToLower(u), -1) {
				for _, svc := range byWorkload[m[2]+"/"+m[1]] {
					for c := range code(svc) {
						add(id, c, "calls", LinkEvidence{Origin: "rule", Note: "Its summary uses " + u, Repo: w.repos[id].Name})
					}
				}
			}
		}
	}

	// Engineers: their links, the catalog's links they hid, and what isn't ours.
	answered := map[uuid.UUID]map[string]bool{}
	answer := func(repo uuid.UUID, ref string) {
		if answered[repo] == nil {
			answered[repo] = map[string]bool{}
		}
		answered[repo][ref] = true
	}
	hidden := map[key]dbq.RepoLink{}
	for _, r := range rows {
		id := r.ID
		switch {
		case r.ToRepo == nil:
			w.external[r.FromRepo] = append(w.external[r.FromRepo], NotOursEntry{ID: r.ID, Uses: r.Uses})
			answer(r.FromRepo, r.Uses)
		case r.Status == "hidden":
			hidden[key{r.FromRepo, *r.ToRepo, r.Kind}] = r
		default:
			note := "Added by an engineer"
			if r.Uses != "" {
				note = "An engineer linked what it names: " + r.Uses
				answer(r.FromRepo, r.Uses)
			}
			add(r.FromRepo, *r.ToRepo, r.Kind, LinkEvidence{Origin: "human", Note: note, LinkID: &id})
		}
	}
	for k, r := range hidden {
		if l := acc[k]; l != nil {
			id := r.ID
			l.Status = "hidden"
			l.Evidence = append(l.Evidence, LinkEvidence{Origin: "human", Note: "Hidden by an engineer", LinkID: &id, Hiding: true})
		}
	}

	for _, l := range acc {
		w.links = append(w.links, *l)
	}
	name := func(id uuid.UUID) string { return w.repos[id].Name }
	slices.SortFunc(w.links, func(a, b Link) int {
		return cmp.Or(strings.Compare(name(a.From), name(b.From)), strings.Compare(name(a.To), name(b.To)), strings.Compare(a.Kind, b.Kind))
	})

	// The references the Indexer couldn't match: those that could be ours wait for an engineer's
	// answer, or for the Indexer to read the repository again once the catalog knows more.
	for _, c := range refs {
		if answered[c.RepoID][c.Reference] {
			continue
		}
		r := Reference{Reference: c.Reference, Kind: c.Kind, Path: c.Path, Line: int(c.Line), Excerpt: c.Excerpt, Quote: c.Quote, Commit: c.CommitSha}
		if c.External {
			w.outside[c.RepoID] = append(w.outside[c.RepoID], r)
		} else {
			w.unknown[c.RepoID] = append(w.unknown[c.RepoID], r)
		}
	}
	return w, nil
}

// better reports whether f says more about where a service runs than g: a workload over a chart,
// a workload with a namespace over one without.
func better(f, g catalog.Fact) bool {
	if f.Kind != g.Kind {
		return f.Kind == "workload"
	}
	return f.Kind == "workload" && strings.HasPrefix(g.Value, "-/") && !strings.HasPrefix(f.Value, "-/")
}

// shortName is a repository's own name, without its group: billing-api of payments/billing-api.
func shortName(name string) string {
	return name[strings.LastIndex(name, "/")+1:]
}

// LinkInput is an engineer's link.
type LinkInput struct {
	From uuid.UUID `json:"from"`
	To   uuid.UUID `json:"to"`
	Kind string    `json:"kind" enum:"calls,library,deploys"`
	Uses string    `json:"uses,omitempty" maxLength:"500" doc:"The reference of From's this link answers"`
}

// Add stores an engineer's link. A hidden link of the same kind is shown again.
func (s *Service) Add(ctx context.Context, by core.User, in LinkInput) error {
	switch {
	case !slices.Contains(Kinds, in.Kind):
		return core.Invalid("Unknown kind of link.")
	case in.From == in.To:
		return core.Invalid("A repository can't link to itself.")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		for _, id := range []uuid.UUID{in.From, in.To} {
			if _, err := q.GetRepo(ctx, id); errors.Is(err, pgx.ErrNoRows) {
				return core.Invalid("Unknown repository.")
			} else if err != nil {
				return err
			}
		}
		uses := strings.TrimSpace(in.Uses)
		if uses != "" {
			if err := q.ClearUses(ctx, dbq.ClearUsesParams{FromRepo: in.From, Uses: uses}); err != nil {
				return err
			}
		}
		l, err := q.AddRepoLink(ctx, dbq.AddRepoLinkParams{FromRepo: in.From, ToRepo: in.To, Kind: in.Kind, Uses: uses, CreatedBy: &by.ID})
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo_link.add", l.ID.String(), map[string]any{"from": in.From, "to": in.To, "kind": in.Kind, "uses": uses})
	})
}

// Hide hides a link the catalog shows; Remove on the hiding shows it again.
func (s *Service) Hide(ctx context.Context, by core.User, from, to uuid.UUID, kind string) error {
	if !slices.Contains(Kinds, kind) || from == to {
		return core.Invalid("Unknown link.")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		l, err := q.HideRepoLink(ctx, dbq.HideRepoLinkParams{FromRepo: from, ToRepo: to, Kind: kind, CreatedBy: &by.ID})
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo_link.hide", l.ID.String(), map[string]any{"from": from, "to": to, "kind": kind})
	})
}

// NotOurs marks a reference a repository makes as not one of our repositories.
func (s *Service) NotOurs(ctx context.Context, by core.User, from uuid.UUID, uses string) error {
	uses = strings.TrimSpace(uses)
	if uses == "" || len(uses) > 500 {
		return core.Invalid("The reference must have 1 to 500 characters.")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		l, err := q.MarkUsesExternal(ctx, dbq.MarkUsesExternalParams{FromRepo: from, Uses: uses, CreatedBy: &by.ID})
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo_link.external", l.ID.String(), map[string]any{"from": from, "uses": uses})
	})
}

// Remove undoes an engineer's decision: their link, a hiding, or a "not ours".
func (s *Service) Remove(ctx context.Context, by core.User, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		l, err := q.DeleteRepoLink(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return core.ErrNotFound
		}
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo_link.remove", id.String(), map[string]any{"from": l.FromRepo, "to": l.ToRepo, "kind": l.Kind, "status": l.Status, "uses": l.Uses})
	})
}

// RecordGoModule stores the Go module a repository's go.mod declares and the modules it requires
// directly; a repository without a go.mod has neither.
func (s *Service) RecordGoModule(ctx context.Context, repo uuid.UUID, gomod []byte) error {
	module, requires := ParseGoMod(gomod)
	return s.q.SetRepoGoModule(ctx, dbq.SetRepoGoModuleParams{ID: repo, GoModule: module, GoRequires: requires})
}

// ParseGoMod returns a go.mod's module path and its direct requirements. An unreadable file has
// neither.
func ParseGoMod(data []byte) (string, []string) {
	requires := []string{}
	if len(data) == 0 {
		return "", requires
	}
	f, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return "", requires
	}
	module := ""
	if f.Module != nil {
		module = f.Module.Mod.Path
	}
	for _, r := range f.Require {
		if !r.Indirect {
			requires = append(requires, r.Mod.Path)
		}
	}
	return module, requires
}

// Neighbour is a repository related to another one, as the Compactor reads it (D90).
type Neighbour struct {
	ID      uuid.UUID
	Name    string
	HeadSha string
	// Relation says how it's related, from the other repository's side: "deploys this
	// repository", "this repository calls it".
	Relation    string
	Purpose     string
	Unconfirmed bool
	// Direct: linked to the repository itself, not only along a chain of deploys links.
	Direct bool
}

// Neighbours returns every repository's neighbours: those linked to it directly (hidden links
// left out), and along chains of deploys links those that deploy what deploys it, three steps at
// most. A neighbour linked in several ways is listed once, with every relation.
func (s *Service) Neighbours(ctx context.Context) (map[uuid.UUID][]Neighbour, error) {
	w, err := s.compute(ctx)
	if err != nil {
		return nil, err
	}
	type entry struct {
		relations   []string
		unconfirmed bool
		direct      bool
	}
	out := map[uuid.UUID]map[uuid.UUID]*entry{}
	note := func(repo, other uuid.UUID, relation string, unconfirmed, direct bool) {
		if repo == other {
			return
		}
		if out[repo] == nil {
			out[repo] = map[uuid.UUID]*entry{}
		}
		e := out[repo][other]
		if e == nil {
			e = &entry{unconfirmed: true}
			out[repo][other] = e
		}
		if !slices.Contains(e.relations, relation) {
			e.relations = append(e.relations, relation)
		}
		e.unconfirmed = e.unconfirmed && unconfirmed
		e.direct = e.direct || direct
	}
	deployers := map[uuid.UUID][]Link{} // incoming deploys links, by the deployed repository
	for _, l := range w.links {
		if l.Status == "hidden" {
			continue
		}
		u := l.Status == "unconfirmed"
		switch l.Kind {
		case "deploys":
			note(l.To, l.From, "deploys this repository", u, true)
			note(l.From, l.To, "this repository deploys it", u, true)
			deployers[l.To] = append(deployers[l.To], l)
		case "calls":
			note(l.To, l.From, "calls this repository", u, true)
			note(l.From, l.To, "this repository calls it", u, true)
		case "library":
			note(l.To, l.From, "uses this repository as a library", u, true)
			note(l.From, l.To, "this repository uses it as a library", u, true)
		}
	}
	// What deploys the deployer: a shared chart repository deploying what a deployment
	// repository configures.
	for repo := range w.repos {
		type step struct {
			id    uuid.UUID
			via   string
			depth int
			u     bool
		}
		queue := []step{{repo, "", 0, false}}
		seen := map[uuid.UUID]bool{repo: true}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if cur.depth == 3 {
				continue
			}
			for _, l := range deployers[cur.id] {
				if seen[l.From] {
					continue
				}
				seen[l.From] = true
				u := cur.u || l.Status == "unconfirmed"
				if cur.depth > 0 {
					note(repo, l.From, fmt.Sprintf("deploys %s, which deploys this repository", cur.via), u, false)
				}
				queue = append(queue, step{l.From, w.repos[l.From].Name, cur.depth + 1, u})
			}
		}
	}
	res := map[uuid.UUID][]Neighbour{}
	for repo, others := range out {
		for id, e := range others {
			r := w.repos[id]
			res[repo] = append(res[repo], Neighbour{
				ID: id, Name: r.Name, HeadSha: r.HeadSHA, Relation: strings.Join(e.relations, "; "),
				Purpose: w.purpose[id], Unconfirmed: e.unconfirmed, Direct: e.direct,
			})
		}
		slices.SortFunc(res[repo], func(a, b Neighbour) int { return strings.Compare(a.Name, b.Name) })
	}
	return res, nil
}

// Reads lists the repositories a QA or Engineer run of a repository may read (D91): its direct
// neighbours, those that call or use it first, since a change can break them.
func (s *Service) Reads(ctx context.Context, repo uuid.UUID, _ string) ([]runs.ReadRepo, error) {
	hoods, err := s.Neighbours(ctx)
	if err != nil {
		return nil, err
	}
	var out []runs.ReadRepo
	for _, n := range hoods[repo] {
		if !n.Direct {
			continue
		}
		rel := n.Relation
		if n.Unconfirmed {
			rel += " (unconfirmed)"
		}
		out = append(out, runs.ReadRepo{ID: n.ID, Name: n.Name, HeadSha: n.HeadSha, Relation: rel})
	}
	slices.SortStableFunc(out, func(a, b runs.ReadRepo) int {
		return cmp.Or(callerRank(a.Relation)-callerRank(b.Relation), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

// callerRank: 0 for a repository that calls or uses this one, 1 for the rest.
func callerRank(relation string) int {
	if strings.Contains(relation, "calls this repository") || strings.Contains(relation, "uses this repository") {
		return 0
	}
	return 1
}
