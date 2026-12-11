// Package memorytest provides an in-memory memory engine for tests, so they need neither
// Mem0 nor a model.
package memorytest

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"zunft/internal/memory"
)

// Engine keeps each text as one fact and finds facts that share a word with the query
// (prefixes count, so "retr" finds "retries"). The more words match, the better the hit.
type Engine struct {
	mu    sync.Mutex
	next  int
	facts map[string]fact
	// Adds records every Add call, for tests that check groups and verbatim.
	Adds []Add
}

type Add struct {
	Text string
	Opts memory.AddOptions
}

type fact struct {
	order int
	text  string
}

var _ memory.Engine = (*Engine)(nil)

func New() *Engine { return &Engine{facts: map[string]fact{}} }

func (e *Engine) Add(_ context.Context, text string, opts memory.AddOptions) ([]memory.Fact, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.next++
	id := "fake-" + strconv.Itoa(e.next)
	e.facts[id] = fact{order: e.next, text: text}
	e.Adds = append(e.Adds, Add{Text: text, Opts: opts})
	return []memory.Fact{{EngineID: id, Text: text}}, nil
}

func (e *Engine) Search(_ context.Context, query string, limit int) ([]memory.Hit, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	q := words(query)
	type scored struct {
		id    string
		order int
		score float64
	}
	var found []scored
	for id, f := range e.facts {
		n := 0
		for _, w := range words(f.text) {
			if slices.ContainsFunc(q, func(p string) bool { return strings.HasPrefix(w, p) }) {
				n++
			}
		}
		if n > 0 {
			found = append(found, scored{id, f.order, float64(n)})
		}
	}
	slices.SortFunc(found, func(a, b scored) int {
		if a.score != b.score {
			return int(b.score - a.score)
		}
		return a.order - b.order
	})
	hits := make([]memory.Hit, 0, min(len(found), limit))
	for _, s := range found[:min(len(found), limit)] {
		hits = append(hits, memory.Hit{EngineID: s.id, Score: s.score})
	}
	return hits, nil
}

func (e *Engine) Update(_ context.Context, id, text string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if f, ok := e.facts[id]; ok {
		f.text = text
		e.facts[id] = f
	}
	return nil
}

func (e *Engine) Delete(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.facts, id)
	return nil
}

// Has reports whether the engine still holds the fact.
func (e *Engine) Has(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.facts[id]
	return ok
}

// words splits text into lower-case words of at least two letters or digits.
func words(text string) []string {
	return slices.DeleteFunc(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), func(w string) bool { return len([]rune(w)) < 2 })
}
