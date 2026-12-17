package memory_test

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/memory"
	"zunft/internal/testdb"
)

// scoredEngine is a stub memory engine for the relevance gate (D132): Add stores each text
// as one fact, SetScore chooses the score its hit carries, and Search returns the facts by
// score, best first. The tests need the database but neither Mem0 nor a model.
type scoredEngine struct {
	mu     sync.Mutex
	next   int
	scores map[string]float64
	order  []string
}

func newScoredEngine() *scoredEngine {
	return &scoredEngine{scores: map[string]float64{}}
}

func (e *scoredEngine) Add(_ context.Context, text string, _ memory.AddOptions) ([]memory.Fact, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.next++
	id := "scored-" + strconv.Itoa(e.next)
	e.order = append(e.order, id)
	return []memory.Fact{{EngineID: id, Text: text}}, nil
}

func (e *scoredEngine) SetScore(id string, score float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scores[id] = score
}

func (e *scoredEngine) IDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.order)
}

func (e *scoredEngine) Search(_ context.Context, _ string, limit int) ([]memory.Hit, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	type s struct {
		id    string
		score float64
		order int
	}
	all := make([]s, 0, len(e.order))
	for i, id := range e.order {
		score := e.scores[id]
		if _, ok := e.scores[id]; !ok {
			score = 1 // facts with no score set are perfect matches, like a real engine's top hit
		}
		all = append(all, s{id: id, score: score, order: i})
	}
	slices.SortFunc(all, func(a, b s) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		return a.order - b.order
	})
	hits := make([]memory.Hit, 0, min(len(all), limit))
	for _, s := range all[:min(len(all), limit)] {
		hits = append(hits, memory.Hit{EngineID: s.id, Score: s.score})
	}
	return hits, nil
}

func (e *scoredEngine) Update(context.Context, string, string) error { return nil }
func (e *scoredEngine) Delete(context.Context, string) error         { return nil }

var _ memory.Engine = (*scoredEngine)(nil)

type scored struct {
	t      *testing.T
	m      *memory.Service
	engine *scoredEngine
	users  map[string]core.User
}

func setupScored(t *testing.T) *scored {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	engine := newScoredEngine()
	e := &scored{t: t, m: memory.New(pool, engine, time.Hour, memory.DefaultMinScore, slog.Default()), engine: engine, users: map[string]core.User{}}
	for _, name := range []string{"Lena Hoffmann", "Jonas Weber", "Mira Schulz"} {
		u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: name, DisplayName: name})
		if err != nil {
			t.Fatal(err)
		}
		e.users[name] = u
	}
	return e
}

func (e *scored) propose(by core.User, scope memory.Scope, text string) memory.Entry {
	e.t.Helper()
	var owner *core.User
	if scope == memory.Personal {
		owner = &by
	}
	got, err := e.m.Propose(e.t.Context(), core.UserActor(by), owner, memory.ProposeInput{Text: text, Scope: scope, Source: "test"})
	if err != nil {
		e.t.Fatal(err)
	}
	if len(got) != 1 {
		e.t.Fatalf("want one entry, got %d", len(got))
	}
	return got[0]
}

func (e *scored) contents(entries []memory.Entry) []string {
	out := make([]string, len(entries))
	for i, en := range entries {
		out[i] = en.Content
	}
	return out
}

func TestSearchDropsHitsBelowTheRelevanceGate(t *testing.T) {
	e := setupScored(t)
	ledger := e.propose(e.users["Lena Hoffmann"], memory.Personal, "The ledger stub must run for integration tests")
	flatcar := e.propose(e.users["Lena Hoffmann"], memory.Personal, "Flatcar runs the flatcar service")
	e.propose(e.users["Lena Hoffmann"], memory.Personal, "Sourdough needs water, flour and salt")
	ids := e.engine.IDs()
	// The engine's ranking, best first: the ledger fact, then flatcar; the sourdough fact
	// is unrelated and scores below the gate.
	e.engine.SetScore(ids[0], 0.9)
	e.engine.SetScore(ids[1], 0.7)
	e.engine.SetScore(ids[2], 0.2)

	got := func() []string {
		entries, err := e.m.Search(e.t.Context(), e.users["Lena Hoffmann"], "flatcar ledger", "", 10)
		if err != nil {
			t.Fatal(err)
		}
		return e.contents(entries)
	}()
	if want := []string{ledger.Content, flatcar.Content}; !slices.Equal(got, want) {
		t.Errorf("search = %q, want %q (the low-scoring hit must be gone, the order kept)", got, want)
	}

	// Nothing reaches the cutoff: search is the empty list, not nil, so the API answers [].
	for _, id := range ids {
		e.engine.SetScore(id, 0.1)
	}
	entries, err := e.m.Search(e.t.Context(), e.users["Lena Hoffmann"], "flatcar ledger", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	got = e.contents(entries)
	if got == nil || len(got) != 0 {
		t.Errorf("search with no hit at the cutoff = %v, want the empty list", got)
	}
}

func TestKnownReturnsNilWhenNothingReachesTheGate(t *testing.T) {
	e := setupScored(t)
	fact := e.propose(e.users["Jonas Weber"], memory.Team, "The flatcar service runs on Flatcar Linux")
	ids := e.engine.IDs()
	e.engine.SetScore(ids[0], 0.3)

	got, err := e.m.Known(e.t.Context(), "purple elephant submarine", 5)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Errorf("known with nothing relevant = %q, want nil (the learner must treat it as unknown)", got)
	}

	e.engine.SetScore(ids[0], 0.8)
	got, err = e.m.Known(e.t.Context(), "flatcar", 5)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{fact.Content}; !slices.Equal(got, want) {
		t.Errorf("known with a relevant hit = %q, want %q", got, want)
	}
}
