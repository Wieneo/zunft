package egress

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Term is an internal name, and where Zunft knows it from.
type Term struct {
	ID     *uuid.UUID `json:"id" doc:"Set for names added by hand"`
	Text   string     `json:"text"`
	Source string     `json:"source" enum:"manual,repository,person,email domain,git host,service,image registry,jira,issue key"`
	// Ordinary: the name is made of ordinary words (Ledger, cluster-management). It's refused in
	// the forms code writes it (billing-api, billing_api, billingApi, billingapi) and spelt out
	// or split up; as plain words, "ledger" or "billing api", the judge decides from the context
	// (D79). Otherwise the name is distinctive and refused in any spelling.
	Ordinary bool `json:"ordinary"`
	// Chosen: an engineer chose the kind; otherwise Zunft did, from its word lists.
	Chosen bool `json:"chosen"`
	// Fixed: always distinctive, whatever its words: hosts, email domains, people, issue keys.
	Fixed bool `json:"fixed"`
}

// An issue key term is a Jira project's key: it matches the project's issue keys (PAY-123),
// not the word on its own, which is often a plain one (PAY, OPS).
const issueKeySource = "issue key"

// fixedSources are always distinctive: hosts and domains aren't words, and people's names are
// personal data.
var fixedSources = map[string]bool{"person": true, "email domain": true, "git host": true, "image registry": true, issueKeySource: true}

// Match returns the first term the text contains in a form that's always refused: a distinctive
// name in any spelling, ignoring case and punctuation ("Billing API" matches the repository
// billing-api), longer ones also spaced out or run together on word boundaries
// ("b i l l i n g a p i", "billingapi"; "for example organisations" doesn't match example-org);
// an ordinary-word name only as code writes it, spelt out or split up.
func Match(terms []Term, text string) (Term, bool) {
	t, ok, _ := scan(terms, text)
	return t, ok
}

// Mentions returns the ordinary-word names the text uses as plain words ("ledger", "billing
// api"): not refused on their own, the judge decides whether the text means ours (D79).
func Mentions(terms []Term, text string) []Term {
	_, _, m := scan(terms, text)
	return m
}

func scan(terms []Term, text string) (Term, bool, []Term) {
	n := normalize(text)
	t := " " + n + " "
	words := strings.Fields(n)
	var collapsed strings.Builder
	starts, ends := map[int]int{}, map[int]int{} // offset in collapsed → index of the word
	for i, w := range words {
		starts[collapsed.Len()] = i
		collapsed.WriteString(w)
		ends[collapsed.Len()] = i
	}
	all := collapsed.String()
	folded := strings.ToLower(fold(text))
	var mentions []Term
	for _, term := range terms {
		if term.Source == issueKeySource {
			re, err := regexp.Compile(`(?i)(^|[^\p{L}\p{N}])` + regexp.QuoteMeta(term.Text) + `[-_‐‑–][0-9]+`)
			if err == nil && re.MatchString(folded) {
				return term, true, nil
			}
			continue
		}
		nt := normalize(term.Text)
		if nt == "" {
			continue
		}
		tw := strings.Fields(nt)
		plain := strings.Contains(t, " "+nt+" ")
		if plain {
			if !term.Ordinary || (len(tw) > 1 && joined(folded, tw)) {
				return term, true, nil
			}
		}
		// Spaced out, run together or split elsewhere: the same letters on word boundaries,
		// in words other than the name's own.
		c := strings.ReplaceAll(nt, " ", "")
		if len(c) >= 8 || (term.Ordinary && len(tw) > 1) {
			for from := 0; ; {
				i := strings.Index(all[from:], c)
				if i < 0 {
					break
				}
				i += from
				first, okStart := starts[i]
				last, okEnd := ends[i+len(c)]
				if okStart && okEnd && (!term.Ordinary || !slices.Equal(words[first:last+1], tw)) {
					return term, true, nil
				}
				from = i + 1
			}
		}
		if plain {
			mentions = append(mentions, term)
		}
	}
	return Term{}, false, mentions
}

// joined: the text writes the words as one identifier, joined by - _ . / or : (billing-api,
// billing_api), as code and configuration do.
func joined(folded string, words []string) bool {
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = regexp.QuoteMeta(w)
	}
	re, err := regexp.Compile(`(^|[^\p{L}\p{N}])` + strings.Join(parts, `[-_./:]`) + `($|[^\p{L}\p{N}])`)
	return err == nil && re.MatchString(folded)
}

// publicCodeHosts host many organisations: the organisation in a remote's path is the
// internal name, not the host.
var publicCodeHosts = []string{"github.com", "gitlab.com", "bitbucket.org", "codeberg.org"}

// publicRegistries likewise: the organisation in an image's name is ours, not the registry.
var publicRegistries = []string{"docker.io", "ghcr.io", "quay.io", "gcr.io", "registry.k8s.io", "public.ecr.aws", "mcr.microsoft.com", "registry.gitlab.com"}

// Store keeps the names added by hand, and derives the others from what Zunft knows.
type Store struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	ttl  time.Duration

	mu      sync.Mutex
	cached  []Term
	fetched time.Time
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: dbq.New(pool), ttl: time.Minute}
}

// Terms returns all internal names, manual and derived; cached for a minute.
func (s *Store) Terms(ctx context.Context) ([]Term, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil && time.Since(s.fetched) < s.ttl {
		return s.cached, nil
	}
	terms, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	s.cached, s.fetched = terms, time.Now()
	return terms, nil
}

// List returns all internal names as they are now, for the UI: uncached, so a change made on
// another replica, or derived from a new repository, shows at once (live updates).
func (s *Store) List(ctx context.Context) ([]Term, error) { return s.load(ctx) }

func (s *Store) forget() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

func (s *Store) load(ctx context.Context) ([]Term, error) {
	var terms []Term
	seen := map[string]bool{}
	add := func(text, source string, id *uuid.UUID, minLen int) {
		n := normalize(text)
		if len(n) < minLen || seen[n] {
			return
		}
		seen[n] = true
		terms = append(terms, Term{ID: id, Text: text, Source: source})
	}

	manual, err := s.q.ListBlocklistTerms(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range manual {
		add(m.Term, "manual", &m.ID, 2)
	}
	// Derived names are skipped below four characters: too generic to tell anything.
	repos, err := s.q.ListRepos(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		add(r.Name, "repository", nil, 4)
		for part := range strings.SplitSeq(r.Name, "/") {
			add(part, "repository", nil, 4)
		}
		if u, err := url.Parse(r.Remote); err == nil && u.Scheme == "https" && u.Host != "" {
			if slices.Contains(publicCodeHosts, strings.ToLower(u.Hostname())) {
				if org, _, _ := strings.Cut(strings.Trim(u.Path, "/"), "/"); org != "" {
					add(org, "repository", nil, 4)
				}
			} else {
				add(u.Hostname(), "git host", nil, 4)
			}
		}
	}
	// The catalog: our services, and the registries and organisations of our images.
	services, err := s.q.ListServiceNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, name := range services {
		add(name, "service", nil, 4)
	}
	images, err := s.q.ListImageNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, img := range images {
		first, rest, ok := strings.Cut(img, "/")
		if !ok || !strings.ContainsAny(first, ".:") && first != "localhost" {
			continue // a Docker Hub image: docker.io/library/…
		}
		host, _, _ := strings.Cut(first, ":")
		if slices.Contains(publicRegistries, strings.ToLower(host)) {
			if org, _, _ := strings.Cut(rest, "/"); org != "" && org != "library" {
				add(org, "image registry", nil, 4)
			}
		} else {
			add(host, "image registry", nil, 4)
		}
	}
	// Jira: the servers, projects and components, and the projects' issue keys.
	projects, err := s.q.ListJiraNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if u, err := url.Parse(p.Url); err == nil && u.Hostname() != "" {
			add(u.Hostname(), "jira", nil, 4)
		}
		add(p.Name, "jira", nil, 4)
		for _, c := range p.Components {
			add(c, "jira", nil, 4)
		}
		if !seen["issue key "+p.ProjectKey] {
			seen["issue key "+p.ProjectKey] = true
			terms = append(terms, Term{Text: p.ProjectKey, Source: issueKeySource})
		}
	}
	users, err := s.q.ListUserNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		add(u.DisplayName, "person", nil, 4)
		if f := strings.Fields(u.DisplayName); len(f) > 1 {
			add(f[len(f)-1], "person", nil, 4)
		}
		if _, domain, ok := strings.Cut(u.Email, "@"); ok {
			add(domain, "email domain", nil, 4)
		}
	}
	// Each name's kind (D79): fixed sources are distinctive; an engineer's choice counts; else
	// names Zunft derives are ordinary if made of ordinary words, names added by hand distinctive.
	kinds, err := s.q.ListNameKinds(ctx)
	if err != nil {
		return nil, err
	}
	chosen := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		chosen[k.Name] = k.Ordinary
	}
	for i := range terms {
		t := &terms[i]
		if fixedSources[t.Source] {
			t.Fixed = true
			continue
		}
		if o, ok := chosen[normalize(t.Text)]; ok {
			t.Ordinary, t.Chosen = o, true
			continue
		}
		t.Ordinary = t.Source != "manual" && ordinaryWords(t.Text)
	}
	return terms, nil
}

// SetKind records an engineer's choice of a name's kind: ordinary words or distinctive (D79); nil
// gives the choice back to Zunft. Hosts, email domains, people and issue keys stay distinctive.
func (s *Store) SetKind(ctx context.Context, by core.User, text string, ordinary *bool) (Term, error) {
	terms, err := s.load(ctx)
	if err != nil {
		return Term{}, err
	}
	key := normalize(text)
	i := slices.IndexFunc(terms, func(t Term) bool { return normalize(t.Text) == key && t.Source != issueKeySource })
	switch {
	case key == "" || i < 0:
		return Term{}, core.ErrNotFound
	case terms[i].Fixed:
		return Term{}, core.Invalid(fmt.Sprintf("%s is always distinctive: hosts, email domains, people's names and issue keys aren't ordinary words.", terms[i].Text))
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if ordinary == nil {
			if err := q.DeleteNameKind(ctx, key); err != nil {
				return err
			}
		} else if err := q.SetNameKind(ctx, dbq.SetNameKindParams{Name: key, Ordinary: *ordinary, SetBy: &by.ID}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "blocklist.kind", key, map[string]any{"term": terms[i].Text, "ordinary": ordinary})
	})
	s.forget()
	if err != nil {
		return Term{}, err
	}
	terms, err = s.Terms(ctx)
	if err != nil {
		return Term{}, err
	}
	for _, t := range terms {
		if normalize(t.Text) == key && t.Source != issueKeySource {
			return t, nil
		}
	}
	return Term{}, core.ErrNotFound
}

// Add stores a name added by hand.
func (s *Store) Add(ctx context.Context, by core.User, text string) (Term, error) {
	text = strings.TrimSpace(text)
	if n := normalize(text); len(n) < 2 || len(text) > 200 {
		return Term{}, core.Invalid("A name must have 2 to 200 characters, letters or digits among them.")
	}
	var out Term
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		t, err := q.InsertBlocklistTerm(ctx, dbq.InsertBlocklistTermParams{Term: text, CreatedBy: &by.ID})
		if err != nil {
			if strings.Contains(err.Error(), "blocklist_terms_term_idx") {
				return core.Invalid("This name is on the list already.")
			}
			return err
		}
		out = Term{ID: &t.ID, Text: t.Term, Source: "manual"}
		return core.WriteAudit(ctx, q, core.UserActor(by), "blocklist.add", t.ID.String(), map[string]any{"term": t.Term})
	})
	s.forget()
	return out, err
}

// Delete removes a name added by hand.
func (s *Store) Delete(ctx context.Context, by core.User, id uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.DeleteBlocklistTerm(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.ErrNotFound
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "blocklist.delete", id.String(), nil)
	})
	s.forget()
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	return err
}
