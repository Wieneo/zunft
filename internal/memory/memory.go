// Package memory is Zunft's shared memory (docs/src/content/docs/concepts/memory.md): learned facts in four scopes.
// Personal entries are for their owner only and need no review. Shared entries (repo, team,
// global) start as proposals and are used once another engineer confirms them; confirmed
// entries expire unless someone confirms them again.
package memory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

type Scope string

const (
	Personal Scope = "personal"
	Repo     Scope = "repo"
	Team     Scope = "team"
	Global   Scope = "global"
)

func (s Scope) valid() bool { return s == Personal || s == Repo || s == Team || s == Global }

// View is a list in the UI: the review queue, one shared scope, or the viewer's personal memory.
type View string

const (
	ViewReview   View = "review"
	ViewTeam     View = "team"
	ViewRepo     View = "repo"
	ViewGlobal   View = "global"
	ViewPersonal View = "personal"
)

const maxTextLen = 4000

// DefaultMinScore is the engine score a search hit needs to be relevant (D131), the default
// of ZUNFT_MEMORY_MIN_SCORE. Tests share it so they exercise the same gate as production;
// internal/memory/mem0_live_test.go calibrates it against the real engine.
const DefaultMinScore = 0.4

type Proposer struct {
	Kind string `json:"kind" enum:"user,agent,system"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Entry struct {
	ID          uuid.UUID  `json:"id"`
	Content     string     `json:"content"`
	Scope       Scope      `json:"scope" enum:"personal,repo,team,global"`
	ScopeRef    string     `json:"scopeRef" doc:"The repo or service, for scope repo"`
	Status      string     `json:"status" enum:"proposed,confirmed,rejected,expired"`
	Source      string     `json:"source" doc:"Where it came from, e.g. “MCP (opencode)”"`
	SourceLinks []string   `json:"sourceLinks"`
	ProposedBy  Proposer   `json:"proposedBy"`
	Mine        bool       `json:"mine" doc:"A personal entry of the viewer, or proposed by them"`
	SharedFrom  *uuid.UUID `json:"sharedFrom,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	ReviewedBy  string     `json:"reviewedBy,omitempty"`
	ReviewedAt  *time.Time `json:"reviewedAt,omitempty"`
	ReviewNote  string     `json:"reviewNote,omitempty"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
}

type Service struct {
	pool     *pgxpool.Pool
	q        *dbq.Queries
	engine   Engine
	expiry   time.Duration
	minScore float64
	log      *slog.Logger
}

// New returns the memory service. Confirmed shared entries expire after expiry unless someone
// confirms them again; search hits with an engine score below minScore are dropped, so a query
// that matches nothing doesn't suggest unrelated facts (D131).
func New(pool *pgxpool.Pool, engine Engine, expiry time.Duration, minScore float64, log *slog.Logger) *Service {
	return &Service{pool: pool, q: dbq.New(pool), engine: engine, expiry: expiry, minScore: minScore, log: log}
}

// EngineReachable reports whether the memory engine answers. Engines without a health check
// (the test fake) always do.
func (s *Service) EngineReachable(ctx context.Context) bool {
	h, ok := s.engine.(interface{ Healthy(context.Context) error })
	if !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.Healthy(ctx); err != nil {
		s.log.Warn("memory engine unreachable", "err", err)
		return false
	}
	return true
}

func entryFrom(r dbq.MemoryEntry, viewer *core.User) Entry {
	e := Entry{
		ID: r.ID, Content: r.Content, Scope: Scope(r.Scope), ScopeRef: r.ScopeRef, Status: r.Status,
		Source: r.Source, SourceLinks: r.SourceLinks,
		ProposedBy: Proposer{Kind: r.ProposedByKind, ID: r.ProposedByID, Name: r.ProposedByName},
		SharedFrom: r.SharedFrom, CreatedAt: r.CreatedAt, ReviewedBy: r.ReviewedByName, ReviewedAt: r.ReviewedAt,
		ReviewNote: r.ReviewNote, ExpiresAt: r.ExpiresAt,
	}
	if viewer != nil {
		e.Mine = (r.OwnerID != nil && *r.OwnerID == viewer.ID) ||
			(r.ProposedByKind == "user" && r.ProposedByID == viewer.ID.String())
	}
	return e
}

// visible reports whether the viewer may see the entry: their own personal entries and all
// shared ones (proposed shared entries are in everyone's review queue).
func visible(r dbq.MemoryEntry, viewer core.User) bool {
	if Scope(r.Scope) == Personal {
		return r.OwnerID != nil && *r.OwnerID == viewer.ID
	}
	return true
}

func (s *Service) inTx(ctx context.Context, fn func(q *dbq.Queries) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(s.q.WithTx(tx)) })
}

func (s *Service) load(ctx context.Context, id uuid.UUID) (dbq.MemoryEntry, error) {
	r, err := s.q.GetMemory(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, core.ErrNotFound
	}
	return r, err
}

type ProposeInput struct {
	Text        string
	Scope       Scope
	ScopeRef    string
	Source      string
	SourceLinks []string
	// Verbatim keeps the text as one entry. Engineers typing into the UI write the fact
	// they mean; text from tools and agents goes through the model's extraction.
	Verbatim bool
}

func checkScope(scope Scope, ref string) error {
	if !scope.valid() {
		return core.Invalid("The scope must be personal, repo, team or global.")
	}
	if scope == Repo && strings.TrimSpace(ref) == "" {
		return core.Invalid("A repo or service is required for scope repo.")
	}
	return nil
}

// Propose stores what someone learned. owner is set for personal entries, which are usable
// immediately; shared entries require confirmation. The engine may keep several facts, or none.
func (s *Service) Propose(ctx context.Context, by core.Actor, owner *core.User, in ProposeInput) ([]Entry, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" || len(text) > maxTextLen {
		return nil, core.Invalid(fmt.Sprintf("Content must be 1 to %d characters.", maxTextLen))
	}
	if in.Scope == "" {
		in.Scope = Personal
	}
	if err := checkScope(in.Scope, in.ScopeRef); err != nil {
		return nil, err
	}
	if in.Scope == Personal && owner == nil {
		return nil, core.Invalid("Only users have personal memory.")
	}
	status, ref := "proposed", strings.TrimSpace(in.ScopeRef)
	var ownerID *uuid.UUID
	ownerKey := ""
	if in.Scope == Personal {
		status, ref, ownerID, ownerKey = "confirmed", "", &owner.ID, owner.ID.String()
	} else if in.Scope != Repo {
		ref = ""
	}
	facts, err := s.engine.Add(ctx, text, AddOptions{Verbatim: in.Verbatim, Group: groupOf(in.Scope, ref, ownerKey)})
	if err != nil {
		return nil, fmt.Errorf("memory engine: %w", err)
	}
	links := in.SourceLinks
	if links == nil {
		links = []string{}
	}
	out := make([]Entry, 0, len(facts))
	err = s.inTx(ctx, func(q *dbq.Queries) error {
		for _, f := range facts {
			r, err := q.InsertMemory(ctx, dbq.InsertMemoryParams{
				EngineID: f.EngineID, Content: f.Text, Scope: string(in.Scope), ScopeRef: ref, OwnerID: ownerID,
				Status: status, Source: in.Source, SourceLinks: links,
				ProposedByKind: by.Kind, ProposedByID: by.ID, ProposedByName: by.Name,
			})
			if err != nil {
				return err
			}
			out = append(out, entryFrom(r, owner))
			if err := core.WriteAudit(ctx, q, by, "memory.propose", r.ID.String(), map[string]any{"scope": r.Scope, "source": in.Source}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Confirm makes a proposed shared entry usable by agents, or extends a confirmed one. Nobody
// confirms their own proposal: shared knowledge is reviewed by a second person.
func (s *Service) Confirm(ctx context.Context, reviewer core.User, id uuid.UUID) (Entry, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	switch {
	case Scope(r.Scope) == Personal:
		return Entry{}, core.Forbidden("Personal memories cannot be confirmed.")
	case r.Status != "proposed" && r.Status != "confirmed" && r.Status != "expired":
		return Entry{}, core.Invalid("Only proposed, confirmed or expired memories can be confirmed.")
	case r.ProposedByKind == "user" && r.ProposedByID == reviewer.ID.String() && r.Status == "proposed":
		return Entry{}, core.Forbidden("You cannot confirm a memory you proposed.")
	}
	expires := time.Now().Add(s.expiry)
	return s.review(ctx, reviewer, r, "confirmed", "", &expires, "memory.confirm")
}

// Reject removes a proposed shared entry from the review queue.
func (s *Service) Reject(ctx context.Context, reviewer core.User, id uuid.UUID, note string) (Entry, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	if Scope(r.Scope) == Personal || r.Status != "proposed" {
		return Entry{}, core.Invalid("Only proposed shared memories can be rejected.")
	}
	e, err := s.review(ctx, reviewer, r, "rejected", strings.TrimSpace(note), nil, "memory.reject")
	if err == nil {
		if err := s.engine.Delete(ctx, r.EngineID); err != nil {
			s.log.Warn("memory engine: delete rejected entry", "id", r.ID, "err", err)
		}
	}
	return e, err
}

func (s *Service) review(ctx context.Context, reviewer core.User, r dbq.MemoryEntry, status, note string, expires *time.Time, action string) (Entry, error) {
	var e Entry
	err := s.inTx(ctx, func(q *dbq.Queries) error {
		row, err := q.SetMemoryReview(ctx, dbq.SetMemoryReviewParams{
			ID: r.ID, Status: status, ReviewedBy: &reviewer.ID, ReviewedByName: reviewer.DisplayName,
			ReviewNote: note, ExpiresAt: expires,
		})
		if err != nil {
			return err
		}
		e = entryFrom(row, &reviewer)
		details := map[string]any{"scope": row.Scope}
		if note != "" {
			details["note"] = note
		}
		return core.WriteAudit(ctx, q, core.UserActor(reviewer), action, row.ID.String(), details)
	})
	return e, err
}

type EditInput struct {
	Content  string // empty: unchanged
	Scope    Scope  // empty: unchanged; personal entries stay personal (share them instead)
	ScopeRef string
}

// Edit changes an entry's text or shared scope. Owners edit their personal entries; anyone
// edits shared ones, and an edited confirmed entry goes back to review.
func (s *Service) Edit(ctx context.Context, editor core.User, id uuid.UUID, in EditInput) (Entry, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	personal := Scope(r.Scope) == Personal
	if personal && (r.OwnerID == nil || *r.OwnerID != editor.ID) {
		return Entry{}, core.ErrNotFound
	}
	if r.Status == "rejected" || r.Status == "expired" {
		return Entry{}, core.Invalid("Rejected or expired memories cannot be edited.")
	}
	content := cmp.Or(strings.TrimSpace(in.Content), r.Content)
	if len(content) > maxTextLen {
		return Entry{}, core.Invalid(fmt.Sprintf("Content must be 1 to %d characters.", maxTextLen))
	}
	scope, ref := Scope(r.Scope), r.ScopeRef
	if in.Scope != "" && in.Scope != scope {
		if personal || in.Scope == Personal {
			return Entry{}, core.Invalid("The scope of a personal memory cannot be changed. Share it instead.")
		}
		scope = in.Scope
	}
	if scope == Repo {
		ref = cmp.Or(strings.TrimSpace(in.ScopeRef), ref)
	} else {
		ref = ""
	}
	if err := checkScope(scope, ref); err != nil {
		return Entry{}, err
	}
	if content != r.Content {
		if err := s.engine.Update(ctx, r.EngineID, content); err != nil {
			return Entry{}, fmt.Errorf("memory engine: %w", err)
		}
	}
	var e Entry
	err = s.inTx(ctx, func(q *dbq.Queries) error {
		row, err := q.UpdateMemoryContent(ctx, dbq.UpdateMemoryContentParams{ID: r.ID, Content: content, Scope: string(scope), ScopeRef: ref})
		if err != nil {
			return err
		}
		if !personal && row.Status == "confirmed" {
			// Changed knowledge is reviewed again before agents use it.
			if row, err = q.SetMemoryReview(ctx, dbq.SetMemoryReviewParams{ID: r.ID, Status: "proposed", ReviewedByName: ""}); err != nil {
				return err
			}
		}
		e = entryFrom(row, &editor)
		return core.WriteAudit(ctx, q, core.UserActor(editor), "memory.edit", row.ID.String(), map[string]any{"scope": row.Scope})
	})
	return e, err
}

// Share proposes a copy of a personal entry for a shared scope; the personal entry stays.
func (s *Service) Share(ctx context.Context, owner core.User, id uuid.UUID, scope Scope, ref string) (Entry, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	if Scope(r.Scope) != Personal || r.OwnerID == nil || *r.OwnerID != owner.ID {
		return Entry{}, core.ErrNotFound
	}
	if scope == Personal {
		return Entry{}, core.Invalid("Scope must be repo, team or global.")
	}
	if err := checkScope(scope, ref); err != nil {
		return Entry{}, err
	}
	if scope != Repo {
		ref = ""
	}
	facts, err := s.engine.Add(ctx, r.Content, AddOptions{Verbatim: true, Group: groupOf(scope, ref, "")})
	if err != nil {
		return Entry{}, fmt.Errorf("memory engine: %w", err)
	}
	if len(facts) == 0 {
		return Entry{}, errors.New("memory engine kept nothing")
	}
	var e Entry
	err = s.inTx(ctx, func(q *dbq.Queries) error {
		row, err := q.InsertMemory(ctx, dbq.InsertMemoryParams{
			EngineID: facts[0].EngineID, Content: r.Content, Scope: string(scope), ScopeRef: strings.TrimSpace(ref),
			Status: "proposed", Source: r.Source, SourceLinks: r.SourceLinks, ProposedByKind: "user",
			ProposedByID: owner.ID.String(), ProposedByName: owner.DisplayName, SharedFrom: &r.ID,
		})
		if err != nil {
			return err
		}
		e = entryFrom(row, &owner)
		return core.WriteAudit(ctx, q, core.UserActor(owner), "memory.share", row.ID.String(), map[string]any{"scope": row.Scope, "from": r.ID.String()})
	})
	return e, err
}

// Delete removes one of the owner's personal entries. Shared entries are rejected or expire.
func (s *Service) Delete(ctx context.Context, owner core.User, id uuid.UUID) error {
	r, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if Scope(r.Scope) != Personal || r.OwnerID == nil || *r.OwnerID != owner.ID {
		return core.ErrNotFound
	}
	if err := s.engine.Delete(ctx, r.EngineID); err != nil {
		return fmt.Errorf("memory engine: %w", err)
	}
	return s.inTx(ctx, func(q *dbq.Queries) error {
		if err := q.DeleteMemory(ctx, r.ID); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(owner), "memory.delete", r.ID.String(), nil)
	})
}

func (s *Service) Get(ctx context.Context, viewer core.User, id uuid.UUID) (Entry, error) {
	r, err := s.load(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	if !visible(r, viewer) {
		return Entry{}, core.ErrNotFound
	}
	return entryFrom(r, &viewer), nil
}

// List returns one view, newest first.
func (s *Service) List(ctx context.Context, viewer core.User, view View, limit int) ([]Entry, error) {
	limit = min(max(limit, 1), 200)
	var (
		rows []dbq.MemoryEntry
		err  error
	)
	switch view {
	case ViewReview:
		rows, err = s.q.ListMemoryByStatusScope(ctx, dbq.ListMemoryByStatusScopeParams{Status: "proposed", MaxRows: int32(limit)})
	case ViewTeam, ViewRepo, ViewGlobal:
		scope := string(view)
		rows, err = s.q.ListMemoryByStatusScope(ctx, dbq.ListMemoryByStatusScopeParams{Status: "confirmed", Scope: &scope, MaxRows: int32(limit)})
	case ViewPersonal:
		rows, err = s.q.ListPersonalMemory(ctx, dbq.ListPersonalMemoryParams{OwnerID: &viewer.ID, MaxRows: int32(limit)})
	default:
		return nil, core.Invalid("Unknown view.")
	}
	if err != nil {
		return nil, err
	}
	out := make([]Entry, len(rows))
	for i, r := range rows {
		out[i] = entryFrom(r, &viewer)
	}
	return out, nil
}

// Search finds confirmed entries the viewer may use: their personal memory and confirmed shared
// entries. With a view, only that view's entries count.
func (s *Service) Search(ctx context.Context, viewer core.User, query string, view View, limit int) ([]Entry, error) {
	limit = min(max(limit, 1), 100)
	hits, err := s.engine.Search(ctx, query, limit*5)
	if err != nil {
		return nil, fmt.Errorf("memory engine: %w", err)
	}
	hits = slices.DeleteFunc(hits, func(h Hit) bool { return h.Score < s.minScore })
	if len(hits) == 0 {
		return []Entry{}, nil
	}
	ids := make([]string, len(hits))
	rank := make(map[string]int, len(hits))
	for i, h := range hits {
		ids[i] = h.EngineID
		rank[h.EngineID] = i
	}
	rows, err := s.q.MemoryByEngineIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b dbq.MemoryEntry) int { return rank[a.EngineID] - rank[b.EngineID] })
	out := make([]Entry, 0, limit)
	for _, r := range rows {
		if len(out) == limit {
			break
		}
		wantStatus := "confirmed"
		if view == ViewReview {
			wantStatus = "proposed"
		}
		if r.Status != wantStatus || !visible(r, viewer) {
			continue
		}
		if view != "" && view != ViewReview && string(view) != r.Scope {
			continue
		}
		out = append(out, entryFrom(r, &viewer))
	}
	return out, nil
}

// Known returns the shared entries that match the query, confirmed or waiting for review: what
// the team knows already or soon will, so that a proposal doesn't repeat it. Personal entries
// never count.
func (s *Service) Known(ctx context.Context, query string, limit int) ([]string, error) {
	limit = min(max(limit, 1), 50)
	hits, err := s.engine.Search(ctx, query, limit*3)
	if err != nil {
		return nil, fmt.Errorf("memory engine: %w", err)
	}
	hits = slices.DeleteFunc(hits, func(h Hit) bool { return h.Score < s.minScore })
	if len(hits) == 0 {
		return nil, nil
	}
	ids := make([]string, len(hits))
	rank := make(map[string]int, len(hits))
	for i, h := range hits {
		ids[i] = h.EngineID
		rank[h.EngineID] = i
	}
	rows, err := s.q.MemoryByEngineIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b dbq.MemoryEntry) int { return rank[a.EngineID] - rank[b.EngineID] })
	var out []string
	for _, r := range rows {
		if len(out) == limit {
			break
		}
		if r.Scope != string(Personal) && (r.Status == "confirmed" || r.Status == "proposed") {
			out = append(out, r.Content)
		}
	}
	return out, nil
}

func (s *Service) CountProposed(ctx context.Context) (int, error) {
	n, err := s.q.CountProposedMemory(ctx)
	return int(n), err
}

// ExpireDue marks confirmed shared entries whose time is up as expired.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	n := 0
	err := s.inTx(ctx, func(q *dbq.Queries) error {
		ids, err := q.ExpireMemory(ctx)
		if err != nil || len(ids) == 0 {
			return err
		}
		n = len(ids)
		return core.WriteAudit(ctx, q, core.SystemActor(), "memory.expire", "", map[string]any{"count": n})
	})
	return n, err
}
