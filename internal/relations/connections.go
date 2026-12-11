package relations

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/catalog"
	"zunft/internal/db/dbq"
)

// The most repositories and services the Indexer's briefing lists with their details; past that,
// names only, and past maxNames, the Indexer finds the rest with search_repos and get_service.
const (
	detailedNames = 150
	maxNames      = 1000
)

// Known lists, for the Indexer's briefing, the repositories and services it can name as
// connections (D93): each active repository with its remote address, and each service with the
// repositories that have its code, those that deploy it, and its images, which is what files
// usually reference.
func (s *Service) Known(ctx context.Context, self uuid.UUID) (string, error) {
	all, err := s.runs.ListRepos(ctx)
	if err != nil {
		return "", err
	}
	services, err := s.catalog.List(ctx)
	if err != nil {
		return "", err
	}
	byName := map[string]string{}
	var b strings.Builder
	var repos []string
	for _, r := range all {
		if r.ArchivedAt != nil {
			continue
		}
		byName[r.Name] = r.Name
		if r.ID == self {
			fmt.Fprintf(&b, "This repository is %s, at %s.\n\n", r.Name, safeRemote(r.Remote))
			continue
		}
		repos = append(repos, r.Name+" — "+safeRemote(r.Remote))
	}
	slices.Sort(repos)
	list(&b, "Repositories", repos, func(line string) string { return line[:strings.Index(line, " — ")] })

	var lines []string
	for _, svc := range services {
		if svc.Unconfirmed {
			continue
		}
		// Where its code is: the repositories its repo facts name, except those that only deploy it.
		var code, deployed, images []string
		for _, f := range svc.Facts {
			if f.Status == "active" && (f.Kind == "workload" || f.Kind == "chart") && f.Repo != "" && !slices.Contains(deployed, f.Repo) {
				deployed = append(deployed, f.Repo)
			}
		}
		for _, f := range svc.Facts {
			if f.Status != "active" {
				continue
			}
			switch f.Kind {
			case "repo":
				if _, ok := byName[f.Value]; ok && !slices.Contains(code, f.Value) && !slices.Contains(deployed, f.Value) {
					code = append(code, f.Value)
				}
			case "image":
				if len(images) < 3 && !slices.Contains(images, f.Value) {
					images = append(images, f.Value)
				}
			}
		}
		var parts []string
		if len(code) > 0 {
			parts = append(parts, "code in "+strings.Join(code, ", "))
		}
		if len(deployed) > 0 {
			parts = append(parts, "deployed by "+strings.Join(deployed, ", "))
		}
		if len(images) > 0 {
			parts = append(parts, "images "+strings.Join(images, ", "))
		}
		line := svc.Name
		if len(parts) > 0 {
			line += " — " + strings.Join(parts, "; ")
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	b.WriteString("\n")
	list(&b, "Services", lines, func(line string) string { return strings.SplitN(line, " — ", 2)[0] })
	return strings.TrimSpace(b.String()), nil
}

// list writes a section of the known names: with details while it's short, else names only.
func list(b *strings.Builder, title string, lines []string, name func(string) string) {
	if len(lines) == 0 {
		fmt.Fprintf(b, "%s: none yet.\n", title)
		return
	}
	fmt.Fprintf(b, "%s (%d):\n", title, len(lines))
	for i, l := range lines {
		if i == maxNames {
			fmt.Fprintf(b, "- … and %d more: find them with search_repos and get_service.\n", len(lines)-maxNames)
			break
		}
		if len(lines) > detailedNames {
			l = name(l)
		}
		b.WriteString("- " + l + "\n")
	}
}

// safeRemote is a remote address without the credentials someone may have put in it.
func safeRemote(remote string) string {
	if u, err := url.Parse(remote); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return remote
}

// Found is a connection or reference the Indexer reported, once Zunft found it in the file at the
// summarised commit: Line is where its quote is, Excerpt that line. To is the name the Indexer
// gave; Reference, for one it couldn't match.
type Found struct {
	To        string
	Reference string
	External  bool
	Kind      string
	Path      string
	Line      int
	Excerpt   string
	Quote     string
	Note      string
}

// remoteKey is a remote address as the Indexer may write it: without scheme, credentials or .git,
// and host:path the same as host/path. https://gitlab.example.com/payments/deploy.git,
// git@gitlab.example.com:payments/deploy and gitlab.example.com/payments/deploy are one address.
func remoteKey(remote string) string {
	k := strings.ToLower(strings.TrimSpace(remote))
	scheme := false
	if i := strings.Index(k, "://"); i >= 0 {
		k, scheme = k[i+3:], true
	}
	if at, slash := strings.Index(k, "@"), strings.Index(k, "/"); at >= 0 && (slash < 0 || at < slash) {
		k = k[at+1:]
	}
	if colon, slash := strings.Index(k, ":"), strings.Index(k, "/"); !scheme && colon > 0 && (slash < 0 || colon < slash) {
		k = k[:colon] + "/" + k[colon+1:]
	}
	k = strings.TrimSuffix(strings.TrimRight(k, "/"), ".git")
	return strings.TrimRight(k, "/")
}

// RecordConnections replaces what a repository's previous summary read with what the summary
// found (D93). A connection is placed on the repository or service its name matches: the
// repository's full name or remote address (as remoteKey compares them), a service's name, or a
// repository's own name when only one has it. One whose name matches nothing becomes a reference to answer; one to the
// repository itself is left out.
func (s *Service) RecordConnections(ctx context.Context, repo, summary uuid.UUID, commit string, found []Found) (placed, unmatched int, err error) {
	all, err := s.runs.ListRepos(ctx)
	if err != nil {
		return 0, 0, err
	}
	services, err := s.catalog.List(ctx)
	if err != nil {
		return 0, 0, err
	}
	byName, byRemote := map[string]uuid.UUID{}, map[string]uuid.UUID{}
	byShort := map[string][]uuid.UUID{}
	for _, r := range all {
		if r.ArchivedAt != nil {
			continue
		}
		byName[strings.ToLower(r.Name)] = r.ID
		byRemote[remoteKey(r.Remote)] = r.ID
		short := strings.ToLower(shortName(r.Name))
		byShort[short] = append(byShort[short], r.ID)
	}
	known := map[string]bool{}
	for _, svc := range services {
		if !svc.Unconfirmed {
			known[svc.Name] = true
		}
	}
	place := func(to string) (*uuid.UUID, string) {
		t := strings.ToLower(strings.TrimSpace(to))
		if id, ok := byName[t]; ok {
			return &id, ""
		}
		if id, ok := byRemote[remoteKey(to)]; ok {
			return &id, ""
		}
		if n := catalog.Name(to); known[n] {
			return nil, n
		}
		if ids := byShort[t]; len(ids) == 1 {
			return &ids[0], ""
		}
		return nil, ""
	}

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.DeleteRepoConnections(ctx, repo); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, f := range found {
			p := dbq.InsertRepoConnectionParams{
				RepoID: repo, SummaryID: summary, CommitSha: commit, Kind: f.Kind, Path: f.Path,
				Line: int32(f.Line), Excerpt: f.Excerpt, Quote: f.Quote, Note: f.Note, Reference: f.Reference, External: f.External,
			}
			if f.To != "" {
				p.ToRepo, p.ToService = place(f.To)
				if p.ToRepo == nil && p.ToService == "" {
					p.Reference = f.To // not on the list after all
				}
			}
			if p.ToRepo != nil && *p.ToRepo == repo {
				continue
			}
			k := fmt.Sprint(p.Kind, p.ToRepo, p.ToService, p.Reference, p.Path, p.Line)
			if seen[k] {
				continue
			}
			seen[k] = true
			if p.ToRepo != nil || p.ToService != "" {
				placed++
			} else {
				unmatched++
			}
			if err := q.InsertRepoConnection(ctx, p); err != nil {
				return err
			}
		}
		return nil
	})
	return placed, unmatched, err
}
