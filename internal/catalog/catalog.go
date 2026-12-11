package catalog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Kinds of facts, as people read them.
var Kinds = []string{"repo", "workload", "image", "chart", "program", "owner", "depends_on", "alert_rule"}

type Service struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Team        string    `json:"team"`
	Tier        *int      `json:"tier"`
	Description string    `json:"description"`
	Facts       []Fact    `json:"facts"`
	// Unconfirmed: the service itself is only a guess so far.
	Unconfirmed bool      `json:"unconfirmed"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type Fact struct {
	ID        uuid.UUID `json:"id"`
	Service   string    `json:"service"`
	Kind      string    `json:"kind" enum:"repo,workload,image,chart,program,owner,depends_on,alert_rule"`
	Value     string    `json:"value"`
	Origin    string    `json:"origin" enum:"agent,rule,guess,human" doc:"agent: the Indexer reported it (D81); rule, guess: discovery before D81; human: an engineer"`
	Status    string    `json:"status" enum:"active,unconfirmed,rejected"`
	Repo      string    `json:"repo" doc:"Where discovery saw it"`
	Path      string    `json:"path"`
	Commit    string    `json:"commit"`
	Rule      string    `json:"rule"`
	CreatedAt time.Time `json:"createdAt"`
}

type Catalog struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

func New(pool *pgxpool.Pool) *Catalog { return &Catalog{pool: pool, q: dbq.New(pool)} }

// Apply stores one discovery pass over a repository: new facts are added (guesses unconfirmed),
// known ones marked as seen, and facts the pass didn't see again are removed. It returns how many
// facts are new and how many went away.
func (c *Catalog) Apply(ctx context.Context, repoID uuid.UUID, commit string, found []Found) (added, removed int, err error) {
	err = pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		q := c.q.WithTx(tx)
		ids := map[string]uuid.UUID{}
		for _, f := range found {
			id, ok := ids[f.Service]
			if !ok {
				s, err := q.UpsertService(ctx, f.Service)
				if err != nil {
					return fmt.Errorf("service %s: %w", f.Service, err)
				}
				id, ids[f.Service] = s.ID, s.ID
			}
			origin, status := "rule", "active"
			switch {
			case f.Guess:
				origin, status = "guess", "unconfirmed"
			case f.Agent:
				origin = "agent"
			}
			r, err := q.UpsertDiscoveredFact(ctx, dbq.UpsertDiscoveredFactParams{
				ServiceID: id, Kind: f.Kind, Value: f.Value, Origin: origin, Status: status,
				RepoID: &repoID, Path: f.Path, CommitSha: commit, Rule: f.Rule,
			})
			if err != nil {
				return err
			}
			if r.Inserted {
				added++
			}
		}
		n, err := q.DeleteStaleFacts(ctx, &repoID)
		if err != nil {
			return err
		}
		removed = int(n)
		if _, err := q.DeleteEmptyServices(ctx); err != nil {
			return err
		}
		if added == 0 && removed == 0 {
			return nil
		}
		return core.WriteAudit(ctx, q, core.SystemActor(), "catalog.discover", repoID.String(),
			map[string]any{"commit": commit, "added": added, "removed": removed})
	})
	return added, removed, err
}

// Names returns the names of all services.
func (c *Catalog) Names(ctx context.Context) (map[string]bool, error) {
	rows, err := c.q.ListServices(ctx)
	names := make(map[string]bool, len(rows))
	for _, s := range rows {
		names[s.Name] = true
	}
	return names, err
}

// List returns every service with its facts, rejected ones left out.
func (c *Catalog) List(ctx context.Context) ([]Service, error) {
	rows, err := c.q.ListServices(ctx)
	if err != nil {
		return nil, err
	}
	facts, err := c.q.ListServiceFacts(ctx)
	if err != nil {
		return nil, err
	}
	byService := map[uuid.UUID][]Fact{}
	for _, f := range facts {
		if f.Status == "rejected" {
			continue
		}
		byService[f.ServiceID] = append(byService[f.ServiceID], factFrom(f, ""))
	}
	out := make([]Service, 0, len(rows))
	for _, s := range rows {
		svc := Service{ID: s.ID, Name: s.Name, Team: s.Team, Description: s.Description, UpdatedAt: s.UpdatedAt, Facts: byService[s.ID]}
		if s.Tier != nil {
			t := int(*s.Tier)
			svc.Tier = &t
		}
		if svc.Facts == nil {
			svc.Facts = []Fact{}
		}
		svc.Unconfirmed = !slices.ContainsFunc(svc.Facts, func(f Fact) bool { return f.Status == "active" })
		for i := range svc.Facts {
			svc.Facts[i].Service = s.Name
		}
		out = append(out, svc)
	}
	return out, nil
}

// Get returns one service by name.
func (c *Catalog) Get(ctx context.Context, name string) (Service, error) {
	all, err := c.List(ctx)
	if err != nil {
		return Service{}, err
	}
	for _, s := range all {
		if s.Name == Name(name) {
			return s, nil
		}
	}
	return Service{}, core.ErrNotFound
}

// Unconfirmed returns the guesses waiting for an engineer, oldest first.
func (c *Catalog) Unconfirmed(ctx context.Context) ([]Fact, error) {
	all, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []Fact
	for _, s := range all {
		for _, f := range s.Facts {
			if f.Status == "unconfirmed" {
				out = append(out, f)
			}
		}
	}
	slices.SortFunc(out, func(a, b Fact) int { return a.CreatedAt.Compare(b.CreatedAt) })
	if out == nil {
		out = []Fact{}
	}
	return out, nil
}

func (c *Catalog) CountUnconfirmed(ctx context.Context) (int, error) {
	n, err := c.q.CountUnconfirmedFacts(ctx)
	return int(n), err
}

// Decide confirms or rejects a guess. A rejected guess isn't proposed again.
func (c *Catalog) Decide(ctx context.Context, by core.User, id uuid.UUID, confirm bool) (Fact, error) {
	status := "rejected"
	if confirm {
		status = "active"
	}
	var out Fact
	err := pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		q := c.q.WithTx(tx)
		f, err := q.DecideServiceFact(ctx, dbq.DecideServiceFactParams{ID: id, Status: status, DecidedBy: &by.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("This fact doesn't wait for a decision.")
		}
		if err != nil {
			return err
		}
		out = factFromRow(f)
		action := "catalog.reject"
		if confirm {
			action = "catalog.confirm"
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), action, id.String(), map[string]any{"kind": f.Kind, "value": f.Value})
	})
	return out, err
}

// AddFact stores an engineer's fact about a service; discovery never overwrites it.
func (c *Catalog) AddFact(ctx context.Context, by core.User, service, kind, value string) (Fact, error) {
	name, value := Name(service), strings.TrimSpace(value)
	switch {
	case name == "":
		return Fact{}, core.Invalid("A service name needs letters or digits.")
	case !slices.Contains(Kinds, kind):
		return Fact{}, core.Invalid("Unknown kind of fact.")
	case value == "" || len(value) > 300:
		return Fact{}, core.Invalid("A value must have 1 to 300 characters.")
	}
	if kind == "depends_on" {
		value = Name(value)
	}
	var out Fact
	err := pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		q := c.q.WithTx(tx)
		s, err := q.UpsertService(ctx, name)
		if err != nil {
			return err
		}
		f, err := q.AddHumanFact(ctx, dbq.AddHumanFactParams{ServiceID: s.ID, Kind: kind, Value: value, DecidedBy: &by.ID})
		if err != nil {
			return err
		}
		out = factFromRow(f)
		out.Service = name
		return core.WriteAudit(ctx, q, core.UserActor(by), "catalog.add", name, map[string]any{"kind": kind, "value": value})
	})
	return out, err
}

// RemoveFact removes an engineer's own fact.
func (c *Catalog) RemoveFact(ctx context.Context, by core.User, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		q := c.q.WithTx(tx)
		n, err := q.DeleteHumanFact(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.Invalid("Only facts entered by hand can be removed; reject a discovered one instead.")
		}
		if _, err := q.DeleteEmptyServices(ctx); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "catalog.remove", id.String(), nil)
	})
}

// Update sets a service's team, tier and description.
func (c *Catalog) Update(ctx context.Context, by core.User, name, team string, tier *int, description string) (Service, error) {
	s, err := c.q.GetServiceByName(ctx, Name(name))
	if errors.Is(err, pgx.ErrNoRows) {
		return Service{}, core.ErrNotFound
	}
	if err != nil {
		return Service{}, err
	}
	var t *int32
	if tier != nil {
		if *tier < 1 || *tier > 3 {
			return Service{}, core.Invalid("Tier must be 1, 2 or 3.")
		}
		v := int32(*tier)
		t = &v
	}
	err = pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		q := c.q.WithTx(tx)
		if _, err := q.UpdateService(ctx, dbq.UpdateServiceParams{ID: s.ID, Team: strings.TrimSpace(team), Tier: t, Description: strings.TrimSpace(description)}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "catalog.update", s.Name, map[string]any{"team": team, "tier": tier})
	})
	if err != nil {
		return Service{}, err
	}
	return c.Get(ctx, s.Name)
}

func factFrom(f dbq.ListServiceFactsRow, service string) Fact {
	return Fact{
		ID: f.ID, Service: service, Kind: f.Kind, Value: f.Value, Origin: f.Origin, Status: f.Status,
		Repo: f.RepoName, Path: f.Path, Commit: f.CommitSha, Rule: f.Rule, CreatedAt: f.CreatedAt,
	}
}

func factFromRow(f dbq.ServiceFact) Fact {
	return Fact{
		ID: f.ID, Kind: f.Kind, Value: f.Value, Origin: f.Origin, Status: f.Status,
		Path: f.Path, Commit: f.CommitSha, Rule: f.Rule, CreatedAt: f.CreatedAt,
	}
}
