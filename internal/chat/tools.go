package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"zunft/internal/briefing"
	"zunft/internal/catalog"
	"zunft/internal/coderead"
	"zunft/internal/core"
	"zunft/internal/indexer"
	"zunft/internal/jira"
	"zunft/internal/memory"
	"zunft/internal/runs"
)

// Prefix starts the name of every tool of Zunft's, so none is mistaken for a tool of the
// caller's: harnesses have a read, a grep and a list of their own.
const Prefix = "zunft_"

// Tool is one of Zunft's tools as the model sees it, and what runs when the model calls it.
type Tool struct {
	Name        string
	Description string
	// Schema is the JSON schema of its arguments.
	Schema json.RawMessage
	// Writes: it changes something (a note into memory). The chat in the UI only reads.
	Writes bool
	// phrase says what a call does, for the person: while it runs ("searching the team's memory
	// for …") and afterwards ("searched the team's memory for …").
	phrase func(args json.RawMessage) (doing, did string)
	// Run does it as the person. An error of core.Invalid's kind reaches the model as the tool's
	// result; any other is logged, and the model is told the lookup failed.
	Run func(ctx context.Context, u core.User, args json.RawMessage) (Found, error)
}

// Found is what a tool hands back.
type Found struct {
	// Text is the result for the model.
	Text string
	// Sources are what it found, for people to look up.
	Sources []ChatSource
	// Case is the case it suggested, for the person to open.
	Case *SuggestedCase
}

// definition is the tool as an OpenAI chat request lists it.
func (t *Tool) definition() json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type":     "function",
		"function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema},
	})
	return b
}

// newTool builds a tool from its typed arguments: the schema comes from the type, and arguments
// the tool doesn't know are ignored, never an error (models carry habits from one tool to the
// next, as with the MCP tools). verbs are what it does, in both forms ("searching", "searched");
// what names what it does it to.
func newTool[In any](name, description string, verbs [2]string, what func(In) string, run func(ctx context.Context, u core.User, in In) (Found, error)) Tool {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err) // a programming error: the input type has no schema
	}
	schema.AdditionalProperties = &jsonschema.Schema{}
	raw, err := json.Marshal(schema)
	if err != nil {
		panic(err)
	}
	parse := func(args json.RawMessage) (In, error) {
		var in In
		if len(args) == 0 {
			return in, nil
		}
		// Some models send the arguments as a JSON string of JSON.
		var s string
		if json.Unmarshal(args, &s) == nil {
			args = json.RawMessage(s)
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return in, core.Invalid("The arguments aren't the JSON object this tool takes: " + err.Error())
		}
		return in, nil
	}
	return Tool{
		Name: Prefix + name, Description: description, Schema: raw,
		phrase: func(args json.RawMessage) (string, string) {
			in, err := parse(args)
			if err != nil {
				return "calling " + name, "called " + name
			}
			w := what(in)
			return verbs[0] + " " + w, verbs[1] + " " + w
		},
		Run: func(ctx context.Context, u core.User, args json.RawMessage) (Found, error) {
			in, err := parse(args)
			if err != nil {
				return Found{}, err
			}
			return run(ctx, u, in)
		},
	}
}

// Knowledge is what the tools read. A nil field leaves its tools out.
type Knowledge struct {
	Memory    *memory.Service
	Repos     *runs.Service
	Summaries *indexer.Service
	Catalog   *catalog.Catalog
	Jira      *jira.Service
	Briefings *briefing.Builder
	// Code reads the repositories' files; nil: no reading of code.
	Code coderead.Reader
	// Cases keeps the cases the model suggests until the person opens them; nil: no suggesting.
	Cases *Store
	// BaseURL is the UI's address, for links to what a tool found.
	BaseURL string
}

func (k *Knowledge) link(path string) string {
	if k.BaseURL == "" {
		return ""
	}
	return strings.TrimRight(k.BaseURL, "/") + path
}

// Tools lists Zunft's tools as things are now. A harness also gets the one that notes a fact in
// memory, and a link with a case it suggests; the chat in the UI only reads, and shows a
// suggested case itself. Jira's tools are left out while no project is connected: a tool that
// can't find anything is a tool a small model calls anyway.
func (k *Knowledge) Tools(ctx context.Context, harness bool) []Tool {
	var out []Tool
	if k.Briefings != nil {
		out = append(out, k.briefingTool())
	}
	if k.Memory != nil {
		out = append(out, k.searchMemory())
		if harness {
			out = append(out, k.proposeMemory())
		}
	}
	if k.Repos != nil && k.Summaries != nil {
		out = append(out, k.searchRepos(), k.repoSummary())
	}
	if k.Repos != nil && k.Code != nil {
		out = append(out, k.listFiles(), k.readFile(), k.searchCode())
	}
	if k.Catalog != nil {
		out = append(out, k.service())
	}
	if k.Jira != nil {
		if on, err := k.Jira.Connected(ctx); err == nil && on {
			out = append(out, k.searchJira(), k.jiraIssue())
		}
	}
	if k.Repos != nil && k.Cases != nil {
		out = append(out, k.suggestCase(harness))
	}
	return out
}

func quote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return "“" + s + "”"
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// repo finds a repository by the name a model gives it: its full name, or its last part where
// only one repository ends in it ("billing-api" for "example-org/billing-api", and the other way
// round).
func (k *Knowledge) repo(ctx context.Context, name string) (runs.Repo, error) {
	name = strings.Trim(strings.TrimSpace(name), "/")
	if name == "" {
		return runs.Repo{}, core.Invalid("Name the repository; find it with " + Prefix + "search_repos.")
	}
	if r, err := k.Repos.RepoByName(ctx, name); err == nil {
		return r, nil
	} else if !errors.Is(err, core.ErrNotFound) {
		return runs.Repo{}, err
	}
	all, err := k.Repos.ListRepos(ctx)
	if err != nil {
		return runs.Repo{}, err
	}
	// The last part alone, too: a model that guesses an organisation in front of a name it was
	// given still means that repository. What comes back names the repository it was.
	last := func(s string) string { return strings.ToLower(s[strings.LastIndex(s, "/")+1:]) }
	var found []runs.Repo
	for _, r := range all {
		if strings.EqualFold(r.Name, name) || last(r.Name) == last(name) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return runs.Repo{}, core.Invalid("No repository named " + name + "; find it with " + Prefix + "search_repos.")
	}
	names := make([]string, len(found))
	for i, r := range found {
		names[i] = r.Name
	}
	return runs.Repo{}, core.Invalid("Several repositories end in " + name + ": " + strings.Join(names, ", ") + ". Give the full name.")
}

func (k *Knowledge) repoSource(r runs.Repo) ChatSource {
	return ChatSource{Kind: "repo", Label: r.Name, URL: k.link("/knowledge/repos/" + r.ID.String())}
}

type briefingArgs struct {
	Repo    string `json:"repo,omitempty" jsonschema:"A repository's name"`
	Ticket  string `json:"ticket,omitempty" jsonschema:"A Jira issue's key or a Zunft task's ID, only if the person named one"`
	Service string `json:"service,omitempty" jsonschema:"A service from the catalog"`
}

func (k *Knowledge) briefingTool() Tool {
	return newTool("get_briefing",
		"Get a briefing before working on something: the ticket and the Jira issues it mentions, the services it touches (owners, workloads, dependencies), the repository's summary and guidelines, related memory, open findings and recent work. Name a repository, a ticket or a service. Call it once at the start of a task.",
		[2]string{"getting", "got"},
		func(in briefingArgs) string {
			return "the briefing for " + first(in.Ticket, in.Repo, in.Service, "the task")
		},
		func(ctx context.Context, u core.User, in briefingArgs) (Found, error) {
			if strings.TrimSpace(in.Repo+in.Ticket+in.Service) == "" {
				return Found{}, core.Invalid("Name a repository, a ticket or a service.")
			}
			text, err := k.Briefings.Build(ctx, u, briefing.Request{Ticket: in.Ticket, Repo: in.Repo, Service: in.Service})
			if err != nil {
				return Found{}, err
			}
			return Found{Text: text, Sources: []ChatSource{{Kind: "briefing", Label: "Briefing for " + first(in.Ticket, in.Repo, in.Service)}}}, nil
		})
}

// first is the first of the values that isn't blank.
func first(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

type queryArgs struct {
	Query string `json:"query" jsonschema:"What to look for, in a few words"`
}

func (k *Knowledge) searchMemory() Tool {
	return newTool("search_memory",
		"Search the team's memory and the person's own: what the team has learned about its services, repositories and ways of working, confirmed by an engineer. Best matches first.",
		[2]string{"searching", "searched"},
		func(in queryArgs) string { return "the team's memory for " + quote(in.Query) },
		func(ctx context.Context, u core.User, in queryArgs) (Found, error) {
			if strings.TrimSpace(in.Query) == "" {
				return Found{}, core.Invalid("Say what to look for.")
			}
			found, err := k.Memory.Search(ctx, u, in.Query, "", 8)
			if err != nil {
				return Found{}, err
			}
			if len(found) == 0 {
				return Found{Text: "No entry matches. Try other words."}, nil
			}
			var b strings.Builder
			var sources []ChatSource
			for _, e := range found {
				scope := string(e.Scope)
				if e.ScopeRef != "" {
					scope += " " + e.ScopeRef
				}
				fmt.Fprintf(&b, "- %s (%s)\n", e.Content, scope)
				sources = append(sources, ChatSource{Kind: "memory", Label: short(e.Content, 80), URL: k.link("/knowledge/memory")})
			}
			return Found{Text: b.String(), Sources: sources}, nil
		})
}

type proposeArgs struct {
	Text  string `json:"text" jsonschema:"One short fact, written so it makes sense on its own"`
	Scope string `json:"scope,omitempty" jsonschema:"personal (default, only this person sees it), repo, team or global (shared once an engineer confirms it)"`
	Repo  string `json:"repo,omitempty" jsonschema:"The repository or service the fact is about; needed for scope repo"`
}

func (k *Knowledge) proposeMemory() Tool {
	t := newTool("propose_memory",
		"Remember one fact worth keeping: a convention, a gotcha, how a service behaves. Personal facts (the default) are usable at once; shared ones (repo, team, global) wait until another engineer confirms them. Never secrets, credentials or personal data.",
		[2]string{"noting", "noted"},
		func(in proposeArgs) string { return "in memory: " + quote(in.Text) },
		func(ctx context.Context, u core.User, in proposeArgs) (Found, error) {
			scope := memory.Scope(strings.ToLower(strings.TrimSpace(in.Scope)))
			var owner *core.User
			if scope == "" || scope == memory.Personal {
				scope, owner = memory.Personal, &u
			}
			stored, err := k.Memory.Propose(ctx, core.UserActor(u), owner, memory.ProposeInput{
				Text: in.Text, Scope: scope, ScopeRef: in.Repo, Source: "Zunft's model endpoint",
			})
			switch {
			case err != nil:
				return Found{}, err
			case len(stored) == 0:
				return Found{Text: "Nothing stored: the memory engine found no fact in it."}, nil
			case scope == memory.Personal:
				return Found{Text: "Stored in the person's memory."}, nil
			}
			return Found{Text: fmt.Sprintf("Proposed for scope %s. Another engineer confirms it before agents use it.", scope)}, nil
		})
	t.Writes = true
	return t
}

type reposArgs struct {
	Query string `json:"query,omitempty" jsonschema:"What the repositories do, in a few words; leave out to list them all"`
}

func (k *Knowledge) searchRepos() Tool {
	return newTool("search_repos",
		"Find the company's repositories by what they do, searching the summaries Zunft keeps of every repository; without words, list them all. Returns each one's name, kind and purpose.",
		[2]string{"looking", "looked"},
		func(in reposArgs) string {
			if strings.TrimSpace(in.Query) == "" {
				return "at the list of repositories"
			}
			return "for repositories about " + quote(in.Query)
		},
		func(ctx context.Context, _ core.User, in reposArgs) (Found, error) {
			all, err := k.Catalogue(ctx)
			if err != nil {
				return Found{}, err
			}
			listAll := func(intro string) (Found, error) {
				if len(all) == 0 {
					return Found{Text: "Zunft knows no repositories yet."}, nil
				}
				var b strings.Builder
				b.WriteString(intro)
				var sources []ChatSource
				for i, r := range all {
					if i == maxListed {
						fmt.Fprintf(&b, "… and %d more; search with words to find one.\n", len(all)-maxListed)
						break
					}
					b.WriteString(r.line())
					sources = append(sources, k.repoSource(r.Repo))
				}
				return Found{Text: b.String(), Sources: sources}, nil
			}
			if strings.TrimSpace(in.Query) == "" {
				return listAll(fmt.Sprintf("The company's %d repositories:\n", len(all)))
			}
			hits, err := k.Summaries.SearchRepos(ctx, in.Query, 8)
			if err != nil {
				return Found{}, err
			}
			if len(hits) == 0 {
				return listAll("No repository's summary matches " + quote(in.Query) + ". These are all of them:\n")
			}
			var b strings.Builder
			var sources []ChatSource
			for _, h := range hits {
				b.WriteString("- ")
				b.WriteString(h.Repo)
				if h.Kind != "" {
					fmt.Fprintf(&b, " (%s)", h.Kind)
				}
				if h.Purpose != "" {
					fmt.Fprintf(&b, ": %s", h.Purpose)
				}
				b.WriteByte('\n')
				sources = append(sources, ChatSource{Kind: "repo", Label: h.Repo, URL: k.link("/knowledge/repos/" + h.RepoID.String())})
			}
			return Found{Text: b.String(), Sources: sources}, nil
		})
}

// maxListed is how many repositories a list names at most.
const maxListed = 80

// CatalogueRepo is a repository with what its newest summary says it is.
type CatalogueRepo struct {
	runs.Repo
	Kind      string
	Languages []string
	Purpose   string
}

func (r CatalogueRepo) line() string {
	var b strings.Builder
	b.WriteString("- " + r.Name)
	var meta []string
	if r.Kind != "" {
		meta = append(meta, r.Kind)
	}
	meta = append(meta, r.Languages...)
	if len(meta) > 0 {
		b.WriteString(" (" + strings.Join(meta, ", ") + ")")
	}
	if r.Purpose != "" {
		b.WriteString(": " + short(r.Purpose, 200))
	}
	b.WriteByte('\n')
	return b.String()
}

// Catalogue lists the active repositories with what their summaries say, by name.
func (k *Knowledge) Catalogue(ctx context.Context) ([]CatalogueRepo, error) {
	if k.Repos == nil {
		return nil, nil
	}
	repos, err := k.Repos.ListRepos(ctx)
	if err != nil {
		return nil, err
	}
	var sums map[uuid.UUID]indexer.SummaryBrief
	if k.Summaries != nil {
		if sums, err = k.Summaries.SummaryOverview(ctx); err != nil {
			return nil, err
		}
	}
	out := []CatalogueRepo{}
	for _, r := range repos {
		if r.ArchivedAt != nil {
			continue
		}
		c := CatalogueRepo{Repo: r}
		if f := sums[r.ID].Fields; f != nil {
			c.Kind, c.Languages, c.Purpose = f.Kind, f.Languages, f.Purpose
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b CatalogueRepo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// RepoList is the list of repositories as the model's instructions carry it: so that the first
// question about them needs no lookup, and the model doesn't guess names.
func (k *Knowledge) RepoList(ctx context.Context) string {
	all, err := k.Catalogue(ctx)
	if err != nil || len(all) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## The company's repositories\n\nZunft knows %d. Use these names with the tools.\n", len(all))
	for i, r := range all {
		if i == maxListed {
			fmt.Fprintf(&b, "… and %d more: find them with %ssearch_repos.\n", len(all)-maxListed, Prefix)
			break
		}
		b.WriteString(r.line())
	}
	return b.String()
}

type repoArgs struct {
	Repo string `json:"repo" jsonschema:"The repository's name, as the person or search_repos gave it"`
}

func (k *Knowledge) repoSummary() Tool {
	return newTool("get_repo_summary",
		"Read Zunft's summary of a repository: what it's for, how to build and test it, its structure, what it offers and uses, where it's deployed, its conventions. Read it before reading a repository's files.",
		[2]string{"reading", "read"},
		func(in repoArgs) string { return "the summary of " + first(in.Repo, "a repository") },
		func(ctx context.Context, _ core.User, in repoArgs) (Found, error) {
			repo, err := k.repo(ctx, in.Repo)
			if err != nil {
				return Found{}, err
			}
			sum, err := k.Summaries.LatestSummary(ctx, repo.ID)
			if err != nil {
				return Found{}, err
			}
			if sum == nil {
				return Found{Text: "Zunft hasn't summarised " + repo.Name + " yet. Its files can be read all the same."}, nil
			}
			text := "Repository " + repo.Name + ", summarised at commit " + sum.Commit + ".\n\n" + sum.Text
			if repo.HeadSHA != "" && repo.HeadSHA != sum.Commit {
				text += "\n\nThe default branch has moved on since this summary was written; details may have changed."
			}
			src := k.repoSource(repo)
			src.Label = "Summary of " + repo.Name
			return Found{Text: text, Sources: []ChatSource{src}}, nil
		})
}

type listArgs struct {
	Repo string `json:"repo" jsonschema:"The repository's name, as the person or search_repos gave it"`
	Path string `json:"path,omitempty" jsonschema:"A directory in it; leave out for the root"`
}

func (k *Knowledge) listFiles() Tool {
	return newTool("list_files",
		"List a directory of one of the company's repositories, at its default branch. Directories end in /. For repositories other than the one you work in.",
		[2]string{"listing", "listed"},
		func(in listArgs) string {
			return first(in.Repo, "a repository") + ": " + first(strings.Trim(in.Path, "./"), "/")
		},
		func(ctx context.Context, _ core.User, in listArgs) (Found, error) {
			repo, err := k.repo(ctx, in.Repo)
			if err != nil {
				return Found{}, err
			}
			l, err := k.Code.List(ctx, repo.ID, in.Path)
			if err != nil {
				return Found{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s at %s, directory %s:\n", repo.Name, shortSHA(l.Commit), first(l.Dir, "/"))
			for _, e := range l.Entries {
				b.WriteString(e)
				b.WriteByte('\n')
			}
			if l.More > 0 {
				fmt.Fprintf(&b, "… and %d more\n", l.More)
			}
			return Found{Text: b.String(), Sources: []ChatSource{k.repoSource(repo)}}, nil
		})
}

type readArgs struct {
	Repo string `json:"repo" jsonschema:"The repository's name, as the person or search_repos gave it"`
	Path string `json:"path" jsonschema:"The file's path in the repository, as a listing or a search gave it"`
	From int    `json:"from,omitempty" jsonschema:"The first line to read; leave out to start at the top"`
	To   int    `json:"to,omitempty" jsonschema:"The last line to read; leave out to read as far as one call goes (400 lines)"`
}

func (k *Knowledge) readFile() Tool {
	return newTool("read_file",
		"Read a file of one of the company's repositories, at its default branch, with line numbers: at most 400 lines a call, so ask for the next lines when a file goes on. For repositories other than the one you work in.",
		[2]string{"reading", "read"},
		func(in readArgs) string { return first(in.Repo, "a repository") + ": " + first(in.Path, "a file") },
		func(ctx context.Context, _ core.User, in readArgs) (Found, error) {
			repo, err := k.repo(ctx, in.Repo)
			if err != nil {
				return Found{}, err
			}
			f, err := k.Code.Read(ctx, repo.ID, in.Path, in.From, in.To)
			if err != nil {
				return Found{}, err
			}
			if f.Lines == 0 {
				return Found{Text: repo.Name + ": " + f.Path + " is empty."}, nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s at %s, %s, lines %d to %d of %d:\n", repo.Name, shortSHA(f.Commit), f.Path, f.From, f.To, f.Lines)
			n := f.From
			for line := range strings.SplitSeq(strings.TrimSuffix(f.Text, "\n"), "\n") {
				fmt.Fprintf(&b, "%d\t%s\n", n, line)
				n++
			}
			if f.To < f.Lines {
				fmt.Fprintf(&b, "… the file goes on: read from line %d.\n", f.To+1)
			}
			label := fmt.Sprintf("%s: %s, lines %d–%d", repo.Name, f.Path, f.From, f.To)
			return Found{Text: b.String(), Sources: []ChatSource{{Kind: "file", Label: label, URL: k.link("/knowledge/repos/" + repo.ID.String())}}}, nil
		})
}

type searchCodeArgs struct {
	Pattern string `json:"pattern" jsonschema:"A word, a phrase or a regular expression; case doesn't matter"`
	Repo    string `json:"repo,omitempty" jsonschema:"The repository's name; leave out to search all of them"`
	Files   string `json:"files,omitempty" jsonschema:"Only files with this name or matching this glob, at any depth, such as go.mod or *.proto"`
	Path    string `json:"path,omitempty" jsonschema:"Only this directory of the repository"`
}

// Searching every repository: how many at once, and the most lines from one.
const (
	searchParallel = 6
	hitsPerRepo    = 6
)

func (k *Knowledge) searchCode() Tool {
	return newTool("search_code",
		"Search the code of the company's repositories at their default branch for a word, a phrase or a regular expression: one repository, or all of them when you leave the repository out. Limit it to files by name, such as go.mod, package.json or *.proto. Returns the matching lines with their repository, file and line.",
		[2]string{"searching", "searched"},
		func(in searchCodeArgs) string {
			where := first(in.Repo, "all repositories")
			if in.Files != "" {
				where += " (" + in.Files + ")"
			}
			return where + " for " + quote(in.Pattern)
		},
		func(ctx context.Context, _ core.User, in searchCodeArgs) (Found, error) {
			if strings.TrimSpace(in.Repo) != "" {
				repo, err := k.repo(ctx, in.Repo)
				if err != nil {
					return Found{}, err
				}
				m, err := k.Code.Search(ctx, repo.ID, in.Pattern, in.Path, in.Files, 0)
				if err != nil {
					return Found{}, err
				}
				if len(m.Hits) == 0 {
					return Found{Text: "No line in " + repo.Name + " matches. Try another word, search all repositories, or list its directories."}, nil
				}
				var b strings.Builder
				fmt.Fprintf(&b, "%s at %s:\n", repo.Name, shortSHA(m.Commit))
				for _, h := range m.Hits {
					fmt.Fprintf(&b, "%s:%d: %s\n", h.Path, h.Line, h.Text)
				}
				if m.More {
					b.WriteString("… and more: search a directory, or for something rarer.\n")
				}
				label := fmt.Sprintf("%s: %s matching %s", repo.Name, lines(len(m.Hits)), quote(in.Pattern))
				return Found{Text: b.String(), Sources: []ChatSource{{Kind: "file", Label: label, URL: k.link("/knowledge/repos/" + repo.ID.String())}}}, nil
			}
			return k.searchAll(ctx, in)
		})
}

// searchAll searches every active repository, a few at once, and keeps a few lines of each.
func (k *Knowledge) searchAll(ctx context.Context, in searchCodeArgs) (Found, error) {
	all, err := k.Catalogue(ctx)
	if err != nil {
		return Found{}, err
	}
	type result struct {
		m   coderead.Matches
		err error
	}
	// What every repository would refuse is refused once, here. A repository that can't be
	// searched (not cloned yet) doesn't stop the others.
	if strings.TrimSpace(in.Pattern) == "" || strings.ContainsAny(in.Pattern, "\x00\n") {
		return Found{}, core.Invalid("Say what to search for: a word, a phrase or a regular expression, on one line.")
	}
	if strings.ContainsAny(in.Files, "\x00\n:") || strings.Contains(in.Files, "..") {
		return Found{}, core.Invalid("Name the files by their name or a glob such as *.proto.")
	}
	results := make([]result, len(all))
	var g errgroup.Group
	g.SetLimit(searchParallel)
	for i, r := range all {
		g.Go(func() error {
			m, err := k.Code.Search(ctx, r.ID, in.Pattern, "", in.Files, hitsPerRepo)
			results[i] = result{m, err}
			return nil
		})
	}
	_ = g.Wait()
	var b strings.Builder
	var sources []ChatSource
	hits, failed := 0, 0
	for i, r := range all {
		res := results[i]
		if res.err != nil {
			failed++
			continue
		}
		if len(res.m.Hits) == 0 || hits >= coderead.MaxHits {
			continue
		}
		fmt.Fprintf(&b, "%s at %s:\n", r.Name, shortSHA(res.m.Commit))
		for _, h := range res.m.Hits {
			fmt.Fprintf(&b, "  %s:%d: %s\n", h.Path, h.Line, h.Text)
			hits++
		}
		if res.m.More {
			b.WriteString("  … and more in this repository\n")
		}
		sources = append(sources, ChatSource{Kind: "file", Label: r.Name + ": " + lines(len(res.m.Hits)), URL: k.link("/knowledge/repos/" + r.ID.String())})
	}
	if failed > 0 {
		fmt.Fprintf(&b, "(%d of %d repositories couldn't be searched.)\n", failed, len(all))
	}
	if hits == 0 {
		text := fmt.Sprintf("No line in the %d repositories matches %s", len(all)-failed, quote(in.Pattern))
		if in.Files != "" {
			text += " in files named " + in.Files
		}
		return Found{Text: text + ". Try another word, or other files."}, nil
	}
	return Found{Text: b.String(), Sources: sources}, nil
}

// lines counts lines in words: "1 line", "3 lines".
func lines(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

type serviceArgs struct {
	Name string `json:"name" jsonschema:"The service's name"`
}

func (k *Knowledge) service() Tool {
	return newTool("get_service",
		"Get a service from the company's service catalog: its repositories, Kubernetes workloads, images, owners and dependencies. Facts marked unconfirmed are guesses no engineer has checked.",
		[2]string{"looking up", "looked up"},
		func(in serviceArgs) string { return "the service " + first(in.Name, "(unnamed)") },
		func(ctx context.Context, _ core.User, in serviceArgs) (Found, error) {
			s, err := k.Catalog.Get(ctx, strings.TrimSpace(in.Name))
			if errors.Is(err, core.ErrNotFound) {
				names, err := k.Catalog.Names(ctx)
				if err != nil {
					return Found{}, err
				}
				var all []string
				for n := range names {
					all = append(all, n)
				}
				slices.Sort(all)
				return Found{Text: "No service with this name. The catalog has: " + strings.Join(all, ", ") + "."}, nil
			}
			if err != nil {
				return Found{}, err
			}
			var b strings.Builder
			b.WriteString("Service " + s.Name)
			if s.Team != "" {
				b.WriteString(", team " + s.Team)
			}
			if s.Tier != nil {
				fmt.Fprintf(&b, ", tier %d", *s.Tier)
			}
			b.WriteByte('\n')
			if s.Description != "" {
				b.WriteString(s.Description + "\n")
			}
			for _, f := range s.Facts {
				fmt.Fprintf(&b, "- %s: %s", f.Kind, f.Value)
				if f.Status == "unconfirmed" {
					b.WriteString(" (unconfirmed)")
				}
				b.WriteByte('\n')
			}
			return Found{Text: b.String(), Sources: []ChatSource{{Kind: "service", Label: "Service " + s.Name, URL: k.link("/knowledge/repos?view=services")}}}, nil
		})
}

func (k *Knowledge) searchJira() Tool {
	return newTool("search_jira",
		"Find issues in the company's Jira projects by their words (summary, description and comments), best matches first, or by key. Use it to learn what was decided, tried or fixed before.",
		[2]string{"searching", "searched"},
		func(in queryArgs) string { return "Jira for " + quote(in.Query) },
		func(ctx context.Context, _ core.User, in queryArgs) (Found, error) {
			if strings.TrimSpace(in.Query) == "" {
				return Found{}, core.Invalid("Say what to look for.")
			}
			hits, err := k.Jira.Search(ctx, in.Query, nil, 10)
			if err != nil {
				return Found{}, err
			}
			if len(hits) == 0 {
				return Found{Text: "No issue matches. Try other words."}, nil
			}
			var b strings.Builder
			var sources []ChatSource
			for _, h := range hits {
				fmt.Fprintf(&b, "- %s (%s, %s): %s\n", h.Key, h.Type, h.Status, h.Summary)
				if h.Snippet != "" {
					fmt.Fprintf(&b, "  %s\n", short(h.Snippet, 240))
				}
				sources = append(sources, ChatSource{Kind: "issue", Label: h.Key + " " + short(h.Summary, 70), URL: h.URL})
			}
			return Found{Text: b.String(), Sources: sources}, nil
		})
}

type issueArgs struct {
	Key string `json:"key" jsonschema:"The issue's key, as the person or search_jira gave it"`
}

// The most of an issue one call returns, in characters: description and comments are cut to fit,
// the newest comments kept.
const issueLimit = 12000

func (k *Knowledge) jiraIssue() Tool {
	return newTool("get_jira_issue",
		"Read a Jira issue: its status, description, links and comments (long ones cut, the newest comments kept).",
		[2]string{"reading", "read"},
		func(in issueArgs) string { return first(strings.ToUpper(in.Key), "a Jira issue") },
		func(ctx context.Context, _ core.User, in issueArgs) (Found, error) {
			is, err := k.Jira.Issue(ctx, in.Key)
			if errors.Is(err, core.ErrNotFound) {
				return Found{Text: "Zunft has no issue with this key; find issues with " + Prefix + "search_jira."}, nil
			}
			if err != nil {
				return Found{}, err
			}
			return Found{Text: is.Text(issueLimit), Sources: []ChatSource{{Kind: "issue", Label: is.Key + " " + short(is.Summary, 70), URL: is.URL}}}, nil
		})
}

type suggestArgs struct {
	Repo        string `json:"repo" jsonschema:"The name of the repository the change starts in"`
	Title       string `json:"title" jsonschema:"What should change, in one line"`
	Description string `json:"description" jsonschema:"What should change and why, complete enough to work from without this conversation: the behaviour wanted, what you found in the code, and what is out of scope"`
}

// suggestCase lets the model propose work to Zunft's agents without starting any: it stores what
// the case would say, and the person opens it in Zunft, as themselves, or doesn't. In a harness
// the person gets there by a link the model passes on; the chat in the UI shows the suggestion
// with a button.
func (k *Knowledge) suggestCase(link bool) Tool {
	description := "Suggest a case to the person: a change Zunft's agents would plan and implement in one of the company's repositories. It only suggests. Nothing starts until the person opens the case in Zunft themselves, where they can still edit it. Use it once the person and you agree that something should be built or changed, not before"
	if link {
		description += "; give them the link it returns."
	} else {
		description += "."
	}
	return newTool("suggest_case", description,
		[2]string{"suggesting", "suggested"},
		func(in suggestArgs) string { return "the case " + quote(in.Title) },
		func(ctx context.Context, u core.User, in suggestArgs) (Found, error) {
			repo, err := k.repo(ctx, in.Repo)
			if err != nil {
				return Found{}, err
			}
			if repo.ArchivedAt != nil {
				return Found{}, core.Invalid(repo.Name + " is archived: nothing is changed there any more.")
			}
			sc, err := k.Cases.Suggest(ctx, u, repo, in.Title, in.Description)
			if err != nil {
				return Found{}, err
			}
			sc.URL = k.link("/work?suggestion=" + sc.ID.String())
			text := "Suggested, not opened: the case “" + sc.Title + "” in " + repo.Name + " waits for the person."
			switch {
			case !link:
				text += " They see it below your answer, with a button to open it and edit it first. Don't write out a link."
			case sc.URL != "":
				text += " Tell them they can open it here, and edit it first: " + sc.URL
			default:
				text += " Tell them they can open it in Zunft."
			}
			text += " Nothing starts before they do."
			return Found{Text: text, Case: &sc}, nil
		})
}
