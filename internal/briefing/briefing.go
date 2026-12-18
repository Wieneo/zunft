// Package briefing assembles what an engineer's tool (or an agent) gets at the start of a task
// (context-layer.md): the ticket, the services it touches from the catalog, the repository's
// guidelines, related memory, open findings and recent work. Fixed rules plus search, within a
// budget; links instead of contents for the rest.
package briefing

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/indexer"
	"zunft/internal/jira"
	"zunft/internal/memory"
	"zunft/internal/runs"
)

// Budget is the briefing's size in characters, about 6k tokens: a fraction of a laptop model's
// context, so most of it stays for the work.
const Budget = 24000

type Builder struct {
	Runs     *runs.Service
	Indexer  *indexer.Service
	Engineer *engineer.Service
	Catalog  *catalog.Catalog
	Findings *findings.Store
	Memory   *memory.Service
	// Jira: a Jira issue as the ticket, and the issues a ticket mentions; nil: no Jira.
	Jira *jira.Service
	// BaseURL is the UI's address, for links.
	BaseURL string
}

// Request names what the briefing is for: a ticket, a repository or a service.
type Request struct {
	Ticket  string // a Jira issue's key, or a Zunft ticket's ID or its first 8 characters as in branch names
	Repo    string
	Service string
}

// Build assembles a briefing for the viewer: their personal memory counts, nobody else's.
func (b *Builder) Build(ctx context.Context, viewer core.User, req Request) (string, error) {
	var w writer
	var repo *runs.Repo
	var query []string

	var mentioned []string // texts that may name Jira issues
	var named string       // a Jira issue's text, which may name repositories and services
	if t := strings.TrimSpace(req.Ticket); t != "" && b.Jira != nil && jiraKey.MatchString(strings.ToUpper(t)) {
		is, err := b.Jira.Issue(ctx, t)
		if errors.Is(err, core.ErrNotFound) {
			return "", core.Invalid("Zunft has no Jira issue " + strings.ToUpper(t) + "; find issues with search_jira.")
		}
		if err != nil {
			return "", err
		}
		query = append(query, is.Summary)
		w.h("Jira " + is.Key)
		w.text(is.Text(8000), 8000)
		w.line(is.URL)
		named = is.Summary + "\n" + is.Description + "\n" + strings.Join(is.Components, " ")
		for _, l := range is.Links {
			mentioned = append(mentioned, l.Key)
		}
		req.Ticket = ""
	}
	if t := strings.TrimSpace(req.Ticket); t != "" {
		wi, err := b.ticket(ctx, t)
		if err != nil {
			return "", err
		}
		repo = &wi.Repo
		query = append(query, wi.Title)
		w.h("Ticket: " + wi.Title)
		w.line(fmt.Sprintf("Repository %s, from %s. %s", wi.Repo.Name, wi.Base, b.link("/work/tasks/"+wi.ID.String())))
		if wi.Description != "" {
			w.text(wi.Description, 4000)
		}
		if cs := wi.ChangeSet; cs != nil {
			w.line(fmt.Sprintf("Latest change set: %s, on %s.", cs.Status, cs.Branch))
		}
		mentioned = append(mentioned, wi.Title, wi.Description)
	}
	if r := strings.TrimSpace(req.Repo); r != "" && repo == nil {
		found, err := b.Runs.RepoByName(ctx, r)
		if err != nil {
			return "", core.Invalid("No repository named " + r + " in the catalog.")
		}
		repo = &found
	}

	// A Jira issue names the repository and services it's about, if any.
	if named != "" && repo == nil {
		if found, err := b.repoNamedIn(ctx, named); err != nil {
			return "", err
		} else if found != nil {
			repo = found
		}
	}

	services, err := b.Catalog.List(ctx)
	if err != nil {
		return "", err
	}
	var mine []catalog.Service
	for _, s := range services {
		if (req.Service != "" && s.Name == catalog.Name(req.Service)) ||
			(repo != nil && slices.ContainsFunc(s.Facts, func(f catalog.Fact) bool {
				return f.Kind == "repo" && f.Value == repo.Name && f.Status == "active"
			})) || (named != "" && mentions(named, s.Name)) {
			mine = append(mine, s)
		}
	}
	if req.Service != "" && len(mine) == 0 {
		return "", core.Invalid("No service named " + req.Service + " in the catalog.")
	}
	if repo == nil && len(mine) == 0 && named == "" {
		return "", core.Invalid("Name a ticket, a repository or a service.")
	}

	if b.Jira != nil && len(mentioned) > 0 {
		issues, more, err := b.Jira.Mentioned(ctx, mentioned...)
		if err != nil {
			return "", err
		}
		if len(issues) > 0 {
			w.h("Jira issues it mentions")
			for _, is := range issues {
				w.line(fmt.Sprintf("- %s: %s (%s, %s)", is.Key, is.Summary, is.Type, is.Status))
			}
			if len(more) > 0 {
				w.line("- also " + strings.Join(more, ", "))
			}
			w.line("Read them with get_jira_issue.")
		}
	}

	if len(mine) > 0 {
		w.h("Services")
		for _, s := range mine {
			query = append(query, s.Name)
			w.line(serviceLine(s, services))
		}
	}

	if repo != nil {
		sum, err := b.Indexer.LatestSummary(ctx, repo.ID)
		if err != nil {
			return "", err
		}
		if sum != nil {
			w.h("About " + repo.Name)
			w.text(sum.Text, 6000)
			w.line(fmt.Sprintf("(Zunft's summary at commit %s of the default branch.)", short(sum.Commit)))
		}
		docs, err := b.Runs.Docs(ctx, repo.ID)
		if err != nil {
			return "", err
		}
		if len(docs) > 0 {
			w.h("Guidelines of " + repo.Name)
			// AGENTS.md and CONTRIBUTING.md first; the README only if there's neither.
			guides := slices.DeleteFunc(slices.Clone(docs), func(d runs.Doc) bool { return d.Path == "README.md" })
			if len(guides) == 0 {
				guides = docs
			}
			for _, d := range guides {
				w.line(fmt.Sprintf("From %s (commit %s):", d.Path, short(d.Commit)))
				w.text(d.Content, 6000)
			}
		}
	}

	if q := strings.Join(query, " "); q != "" {
		entries, err := b.Memory.Search(ctx, viewer, q, "", 6)
		if err != nil {
			w.h("From memory")
			w.line("Memory isn't reachable right now; search it later with search_memory.")
		} else if len(entries) > 0 {
			w.h("From memory (confirmed)")
			for _, e := range entries {
				w.line("- " + e.Content + " (" + string(e.Scope) + ")")
			}
		}
	}

	open, err := b.Findings.List(ctx, "", 500)
	if err != nil {
		return "", err
	}
	var related []findings.Finding
	for _, f := range open {
		if f.Status != enum.FindingNew && f.Status != enum.FindingAcknowledged {
			continue
		}
		if (repo != nil && f.Repo == repo.Name) || slices.ContainsFunc(mine, func(s catalog.Service) bool { return slices.Contains(f.Services, s.Name) }) {
			related = append(related, f)
		}
	}
	if len(related) > 0 {
		w.h("Open findings")
		for i, f := range related {
			if i == 8 {
				w.line(fmt.Sprintf("… and %d more: %s", len(related)-8, b.link("/knowledge/findings")))
				break
			}
			w.line(fmt.Sprintf("- %s: %s", f.Severity, f.Title))
		}
	}

	if repo != nil {
		items, err := b.Engineer.ListWorkItems(ctx, 50)
		if err != nil {
			return "", err
		}
		var recent []string
		for _, wi := range items {
			if wi.Repo.ID == repo.ID && len(recent) < 5 {
				status := "no run yet"
				if wi.ChangeSet != nil {
					status = "change set " + string(wi.ChangeSet.Status)
				} else if wi.LatestRun != nil {
					status = "run " + string(wi.LatestRun.Status)
				}
				recent = append(recent, fmt.Sprintf("- %s (%s)", wi.Title, status))
			}
		}
		if len(recent) > 0 {
			w.h("Recent tickets in " + repo.Name)
			for _, r := range recent {
				w.line(r)
			}
		}
	}
	return w.String(), nil
}

// jiraKey is a Jira issue's key, as a ticket: PAY-123.
var jiraKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,49}-[1-9][0-9]*$`)

// repoNamedIn finds the repository a text names: the first whose name, or the last part of it,
// appears as a word (four characters at least).
func (b *Builder) repoNamedIn(ctx context.Context, text string) (*runs.Repo, error) {
	repos, err := b.Runs.ListRepos(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		if r.ArchivedAt != nil {
			continue
		}
		last := r.Name[strings.LastIndex(r.Name, "/")+1:]
		if (len(last) >= 4 && mentions(text, last)) || mentions(text, r.Name) {
			return &r, nil
		}
	}
	return nil, nil
}

// mentions: the text has the name as a word, ignoring case: "billing-api's timeout" names
// billing-api, "billing-apis" doesn't.
func mentions(text, name string) bool {
	re, err := regexp.Compile(`(?i)(^|[^\pL\pN_-])` + regexp.QuoteMeta(name) + `($|[^\pL\pN_-])`)
	return err == nil && re.MatchString(text)
}

// ticket finds a ticket by its ID or the start of it, as branch names carry it.
func (b *Builder) ticket(ctx context.Context, t string) (engineer.WorkItem, error) {
	t = strings.ToLower(strings.TrimPrefix(t, "zunft/"))
	if len(t) < 8 {
		return engineer.WorkItem{}, core.Invalid("A ticket is named by its ID, or at least its first 8 characters.")
	}
	items, err := b.Engineer.ListWorkItems(ctx, 200)
	if err != nil {
		return engineer.WorkItem{}, err
	}
	for _, wi := range items {
		if strings.HasPrefix(wi.ID.String(), t[:min(len(t), 36)]) {
			return wi, nil
		}
	}
	return engineer.WorkItem{}, core.Invalid("No ticket " + t + ".")
}

func (b *Builder) link(path string) string {
	if b.BaseURL == "" {
		return ""
	}
	return strings.TrimRight(b.BaseURL, "/") + path
}

// serviceLine sums up a service: owners, workloads, what it uses and what uses it.
func serviceLine(s catalog.Service, all []catalog.Service) string {
	by := map[string][]string{}
	for _, f := range s.Facts {
		if f.Status == "active" {
			by[f.Kind] = append(by[f.Kind], f.Value)
		}
	}
	var users []string
	for _, o := range all {
		if slices.ContainsFunc(o.Facts, func(f catalog.Fact) bool {
			return f.Kind == "depends_on" && f.Value == s.Name && f.Status == "active"
		}) {
			users = append(users, o.Name)
		}
	}
	parts := []string{"- " + s.Name}
	if s.Team != "" {
		parts = append(parts, "team "+s.Team)
	}
	for _, k := range []struct{ kind, label string }{
		{"owner", "owners"}, {"repo", "repositories"}, {"workload", "workloads"}, {"depends_on", "uses"},
	} {
		if v := by[k.kind]; len(v) > 0 {
			parts = append(parts, k.label+" "+strings.Join(v, ", "))
		}
	}
	if len(users) > 0 {
		parts = append(parts, "used by "+strings.Join(users, ", "))
	}
	if n := len(by["alert_rule"]); n > 0 {
		parts = append(parts, fmt.Sprintf("%d alert rules", n))
	}
	if s.Unconfirmed {
		parts = append(parts, "(unconfirmed)")
	}
	return strings.Join(parts, "; ")
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// writer collects the briefing in Markdown and stops at the budget.
type writer struct {
	b    strings.Builder
	full bool
}

func (w *writer) h(s string) { w.add("\n## " + s + "\n") }

func (w *writer) line(s string) { w.add(s + "\n") }

// text adds a passage, cut at limit characters.
func (w *writer) text(s string, limit int) {
	s = strings.TrimSpace(s)
	if len(s) > limit {
		s = s[:limit] + "\n…"
	}
	w.add(s + "\n")
}

func (w *writer) add(s string) {
	if w.full {
		return
	}
	if w.b.Len()+len(s) > Budget {
		w.b.WriteString("\n… The briefing ends here, at its size limit.\n")
		w.full = true
		return
	}
	w.b.WriteString(s)
}

func (w *writer) String() string { return strings.TrimSpace(w.b.String()) }
