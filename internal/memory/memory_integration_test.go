package memory_test

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/testdb"
)

type env struct {
	t                 *testing.T
	c                 *core.Core
	m                 *memory.Service
	engine            *memorytest.Engine
	lena, jonas, mira core.User
}

func setup(t *testing.T, expiry time.Duration) *env {
	t.Helper()
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	engine := memorytest.New()
	e := &env{t: t, c: c, m: memory.New(pool, engine, expiry, memory.DefaultMinScore, slog.Default()), engine: engine}
	for _, p := range []struct {
		u    *core.User
		name string
	}{{&e.lena, "Lena Hoffmann"}, {&e.jonas, "Jonas Weber"}, {&e.mira, "Mira Schulz"}} {
		u, err := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: p.name, DisplayName: p.name})
		if err != nil {
			t.Fatal(err)
		}
		*p.u = u
	}
	return e
}

func (e *env) propose(by core.User, scope memory.Scope, ref, text string) memory.Entry {
	e.t.Helper()
	var owner *core.User
	if scope == memory.Personal {
		owner = &by
	}
	got, err := e.m.Propose(e.t.Context(), core.UserActor(by), owner, memory.ProposeInput{Text: text, Scope: scope, ScopeRef: ref, Source: "test"})
	if err != nil {
		e.t.Fatal(err)
	}
	if len(got) != 1 {
		e.t.Fatalf("want one entry, got %d", len(got))
	}
	return got[0]
}

func (e *env) search(viewer core.User, query string) []memory.Entry {
	e.t.Helper()
	got, err := e.m.Search(e.t.Context(), viewer, query, "", 10)
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func TestPersonalMemoryIsPrivateAndNeedsNoReview(t *testing.T) {
	e := setup(t, time.Hour)
	p := e.propose(e.lena, memory.Personal, "", "Run make dev-services before the integration tests")
	if p.Status != "confirmed" || !p.Mine {
		t.Fatalf("personal entry should be usable right away, got %+v", p)
	}
	if got := e.search(e.lena, "integration tests"); len(got) != 1 {
		t.Errorf("owner should find their entry, got %d results", len(got))
	}
	if got := e.search(e.jonas, "integration tests"); len(got) != 0 {
		t.Errorf("others must not find a personal entry, got %+v", got)
	}
	if _, err := e.m.Get(t.Context(), e.jonas, p.ID); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("others must not get a personal entry, got %v", err)
	}
	if err := e.m.Delete(t.Context(), e.jonas, p.ID); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("others must not delete it, got %v", err)
	}
	if err := e.m.Delete(t.Context(), e.lena, p.ID); err != nil {
		t.Errorf("the owner deletes it: %v", err)
	}
}

func TestSharedMemoryNeedsASecondPerson(t *testing.T) {
	e := setup(t, time.Hour)
	s := e.propose(e.lena, memory.Repo, "billing-api", "billing-api's integration tests need the ledger stub running")
	if s.Status != "proposed" {
		t.Fatalf("shared entries start as proposals, got %s", s.Status)
	}
	if got := e.search(e.mira, "ledger stub"); len(got) != 0 {
		t.Error("an unreviewed entry must not show up in search")
	}
	if review, _ := e.m.List(t.Context(), e.mira, memory.ViewReview, 10); len(review) != 1 {
		t.Errorf("everyone sees it in the review queue, got %d", len(review))
	}
	if _, err := e.m.Confirm(t.Context(), e.lena, s.ID); err == nil {
		t.Error("nobody confirms their own proposal")
	}
	c, err := e.m.Confirm(t.Context(), e.jonas, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != "confirmed" || c.ReviewedBy != "Jonas Weber" || c.ExpiresAt == nil {
		t.Errorf("confirmed entry = %+v", c)
	}
	if got := e.search(e.mira, "ledger stub"); len(got) != 1 {
		t.Errorf("a confirmed entry shows up for everyone, got %d", len(got))
	}

	// An edit puts it back into review.
	edited, err := e.m.Edit(t.Context(), e.mira, s.ID, memory.EditInput{Content: "billing-api's integration tests need the ledger stub (make stub-ledger)"})
	if err != nil {
		t.Fatal(err)
	}
	if edited.Status != "proposed" {
		t.Errorf("an edited confirmed entry should be proposed again, got %s", edited.Status)
	}
	if n, _ := e.m.CountProposed(t.Context()); n != 1 {
		t.Errorf("proposed count = %d, want 1", n)
	}
}

func TestRejectAndShare(t *testing.T) {
	e := setup(t, time.Hour)
	s := e.propose(e.lena, memory.Team, "", "Deploy-window silences live in ops-config")
	r, err := e.m.Reject(t.Context(), e.jonas, s.ID, "They moved to Alertmanager's API last week")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "rejected" || r.ReviewNote == "" {
		t.Errorf("rejected entry = %+v", r)
	}
	if _, err := e.m.Confirm(t.Context(), e.mira, s.ID); err == nil {
		t.Error("a rejected entry can't be confirmed")
	}

	p := e.propose(e.jonas, memory.Personal, "", "Combine multiple errors with errors.Join in Go services")
	shared, err := e.m.Share(t.Context(), e.jonas, p.ID, memory.Team, "")
	if err != nil {
		t.Fatal(err)
	}
	if shared.Status != "proposed" || shared.SharedFrom == nil || *shared.SharedFrom != p.ID || shared.Scope != memory.Team {
		t.Errorf("shared entry = %+v", shared)
	}
	if mine, _ := e.m.List(t.Context(), e.jonas, memory.ViewPersonal, 10); len(mine) != 1 {
		t.Errorf("the personal entry stays, got %d", len(mine))
	}
	if _, err := e.m.Share(t.Context(), e.lena, p.ID, memory.Team, ""); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("only the owner shares a personal entry, got %v", err)
	}
}

func TestConfirmedEntriesExpire(t *testing.T) {
	e := setup(t, -time.Minute) // confirmations expire immediately
	s := e.propose(e.lena, memory.Global, "", "All services log in JSON")
	if _, err := e.m.Confirm(t.Context(), e.mira, s.ID); err != nil {
		t.Fatal(err)
	}
	n, err := e.m.ExpireDue(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expired %d entries, want 1", n)
	}
	if got := e.search(e.jonas, "JSON"); len(got) != 0 {
		t.Error("expired entries must not show up in search")
	}
	again, err := e.m.Confirm(t.Context(), e.jonas, s.ID)
	if err != nil || again.Status != "confirmed" {
		t.Errorf("confirming an expired entry again should revive it: %+v, %v", again, err)
	}
}

func TestValidation(t *testing.T) {
	e := setup(t, time.Hour)
	cases := []memory.ProposeInput{
		{Text: "  ", Scope: memory.Team},
		{Text: "x", Scope: "galaxy"},
		{Text: "x", Scope: memory.Repo},
	}
	for _, in := range cases {
		_, err := e.m.Propose(t.Context(), core.UserActor(e.lena), nil, in)
		if _, ok := errors.AsType[*core.ValidationError](err); !ok {
			t.Errorf("%+v: want a validation error, got %v", in, err)
		}
	}
}

func TestEngineGroupsAndVerbatim(t *testing.T) {
	e := setup(t, time.Hour)
	e.propose(e.lena, memory.Personal, "", "I like table-driven tests")
	e.propose(e.lena, memory.Repo, " billing api ", "The ledger stub must run for integration tests")
	team, err := e.m.Propose(t.Context(), core.UserActor(e.jonas), nil, memory.ProposeInput{
		Text: "Every user-visible change goes behind a feature flag", Scope: memory.Team, Verbatim: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []memorytest.Add{
		{Text: "I like table-driven tests", Opts: memory.AddOptions{Group: "personal:" + e.lena.ID.String()}},
		{Text: "The ledger stub must run for integration tests", Opts: memory.AddOptions{Group: "repo:billing-api"}},
		{Text: "Every user-visible change goes behind a feature flag", Opts: memory.AddOptions{Group: "team", Verbatim: true}},
	}
	if len(e.engine.Adds) != len(want) {
		t.Fatalf("adds = %+v", e.engine.Adds)
	}
	for i, w := range want {
		if e.engine.Adds[i] != w {
			t.Errorf("add %d = %+v, want %+v", i, e.engine.Adds[i], w)
		}
	}

	// A shared copy is stored as it is, in the new scope's group.
	p := e.propose(e.jonas, memory.Personal, "", "Combine errors with errors.Join")
	if _, err := e.m.Share(t.Context(), e.jonas, p.ID, memory.Global, ""); err != nil {
		t.Fatal(err)
	}
	if last := e.engine.Adds[len(e.engine.Adds)-1]; last.Opts != (memory.AddOptions{Group: "global", Verbatim: true}) {
		t.Errorf("share add = %+v", last)
	}

	// Rejecting removes the fact from the engine; Zunft keeps the record.
	if _, err := e.m.Reject(t.Context(), e.lena, team[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	if e.engine.Has("fake-3") {
		t.Error("a rejected fact must leave the engine")
	}
}
