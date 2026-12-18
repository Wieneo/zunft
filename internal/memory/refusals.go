package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Refusal is an agent's dispute of a confirmed shared memory: an ack item. A refusal is a
// claim, not a change: the memory keeps serving until an engineer acks it (the entry is
// replaced by the correction, or retired) or rejects it (the entry stays).
type Refusal struct {
	ID           uuid.UUID      `json:"id"`
	MemoryID     *uuid.UUID     `json:"memoryId" doc:"Null once an ack retired the memory"`
	Claim        string         `json:"claim"`
	Correction   string         `json:"correction,omitempty" doc:"The fact that should replace the memory, if the run could say"`
	Status       string         `json:"status" enum:"open,acked,rejected"`
	Refuter      string         `json:"refuter" doc:"The agent that disputes it"`
	CreatedAt    time.Time      `json:"createdAt"`
	Memory       *RefusedMemory `json:"memory,omitempty" doc:"The disputed entry, while it still exists"`
	DecidedBy    string         `json:"decidedBy,omitempty"`
	DecidedAt    *time.Time     `json:"decidedAt,omitempty"`
	DecisionNote string         `json:"decisionNote,omitempty"`
}

// RefusedMemory is what an open refusal disputes, for the person who decides.
type RefusedMemory struct {
	Content     string    `json:"content"`
	Scope       Scope     `json:"scope"`
	ScopeRef    string    `json:"scopeRef"`
	ProposedBy  string    `json:"proposedBy"`
	ConfirmedBy string    `json:"confirmedBy,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

const maxRefusalNote = 1000

// Refuse records an agent's dispute of a confirmed shared memory. One open refusal per entry:
// a second dispute finds the first and is told where to wait.
func (s *Service) Refuse(ctx context.Context, by core.Actor, memoryID uuid.UUID, claim, correction string) (Refusal, error) {
	claim, correction = strings.TrimSpace(claim), strings.TrimSpace(correction)
	if claim == "" || len(claim) > maxTextLen {
		return Refusal{}, core.Invalid(fmt.Sprintf("The claim must be 1 to %d characters.", maxTextLen))
	}
	if len(correction) > maxTextLen {
		return Refusal{}, core.Invalid(fmt.Sprintf("The correction must be at most %d characters.", maxTextLen))
	}
	r, err := s.load(ctx, memoryID)
	if err != nil {
		return Refusal{}, err
	}
	if Scope(r.Scope) == Personal || r.Status != "confirmed" {
		return Refusal{}, core.Invalid("Only a confirmed shared memory can be disputed.")
	}
	var out dbq.MemoryRefusal
	err = s.inTx(ctx, func(q *dbq.Queries) error {
		if _, err := q.OpenRefusalForMemory(ctx, &memoryID); err == nil {
			return core.Invalid("This memory is already disputed and waits for an engineer in Work › To confirm.")
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		row, err := q.InsertMemoryRefusal(ctx, dbq.InsertMemoryRefusalParams{
			MemoryID: &memoryID, Claim: claim, Correction: correction,
			RefuterKind: by.Kind, RefuterID: by.ID, RefuterName: by.Name,
		})
		if err != nil {
			return err
		}
		out = row
		return core.WriteAudit(ctx, q, by, "memory.refuse", row.ID.String(), map[string]any{
			"memory_id": memoryID.String(), "claim": claim, "correction": correction,
		})
	})
	if err != nil {
		return Refusal{}, err
	}
	m := refusedMemoryOf(r)
	view := Refusal{ID: out.ID, MemoryID: out.MemoryID, Claim: out.Claim, Correction: out.Correction,
		Status: out.Status, Refuter: out.RefuterName, CreatedAt: out.CreatedAt, Memory: &m}
	return view, nil
}

// DecideRefusal settles an open refusal. Acked: with a correction the disputed entry's text is
// replaced and stays confirmed; without one the entry is retired. Rejected: the entry stays.
// Nothing changes without the engineer.
func (s *Service) DecideRefusal(ctx context.Context, reviewer core.User, id uuid.UUID, ack bool, note string) (Refusal, error) {
	rf, err := s.q.GetMemoryRefusal(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Refusal{}, core.ErrNotFound
	}
	if err != nil {
		return Refusal{}, err
	}
	if rf.Status != "open" {
		return Refusal{}, core.Invalid("Only an open refusal can be decided.")
	}
	note = strings.TrimSpace(note)
	if !ack && (note == "" || len(note) > maxRefusalNote) {
		return Refusal{}, core.Invalid(fmt.Sprintf("Rejecting a refusal needs a reason of 1 to %d characters.", maxRefusalNote))
	}
	status, action := "acked", "memory.refuse.ack"
	if !ack {
		status, action = "rejected", "memory.refuse.reject"
	}
	var memoryView *RefusedMemory
	err = s.inTx(ctx, func(q *dbq.Queries) error {
		if rf.MemoryID != nil {
			row, err := q.GetMemory(ctx, *rf.MemoryID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if ack && err == nil {
				if rf.Correction != "" {
					if err := s.engine.Update(ctx, row.EngineID, rf.Correction); err != nil {
						return fmt.Errorf("memory engine: %w", err)
					}
					if _, err := q.UpdateMemoryContent(ctx, dbq.UpdateMemoryContentParams{ID: row.ID, Content: rf.Correction, Scope: row.Scope, ScopeRef: row.ScopeRef}); err != nil {
						return err
					}
				} else {
					if err := s.engine.Delete(ctx, row.EngineID); err != nil {
						s.log.Warn("memory engine: delete refused entry", "id", row.ID, "err", err)
					}
					if err := q.DeleteMemory(ctx, row.ID); err != nil {
						return err
					}
				}
			}
			if err == nil {
				m := refusedMemoryOf(row)
				memoryView = &m
			}
		}
		if _, err := q.DecideMemoryRefusal(ctx, dbq.DecideMemoryRefusalParams{ID: id, Status: status, DecidedBy: &reviewer.ID, DecisionNote: note}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(reviewer), action, id.String(), map[string]any{
			"memory_id": rf.MemoryID.String(), "note": note, "correction": rf.Correction,
		})
	})
	if err != nil {
		return Refusal{}, err
	}
	decided := Refusal{ID: rf.ID, MemoryID: rf.MemoryID, Claim: rf.Claim, Correction: rf.Correction,
		Status: status, Refuter: rf.RefuterName, CreatedAt: rf.CreatedAt, Memory: memoryView,
		DecidedBy: reviewer.DisplayName, DecisionNote: note}
	return decided, nil
}

// ListOpenRefusals returns the refusals waiting for an engineer, newest first.
func (s *Service) ListOpenRefusals(ctx context.Context, limit int) ([]Refusal, error) {
	rows, err := s.q.ListOpenRefusals(ctx, int32(min(max(limit, 1), 200)))
	if err != nil {
		return nil, err
	}
	out := make([]Refusal, len(rows))
	for i, r := range rows {
		out[i] = Refusal{
			ID: r.ID, MemoryID: r.MemoryID, Claim: r.Claim, Correction: r.Correction,
			Status: r.Status, Refuter: r.RefuterName, CreatedAt: r.CreatedAt,
			Memory: &RefusedMemory{
				Content: r.Content, Scope: Scope(r.Scope), ScopeRef: r.ScopeRef,
				ProposedBy: r.ProposedByName, ConfirmedBy: r.ReviewedByName, CreatedAt: r.MemoryCreatedAt,
			},
		}
	}
	return out, nil
}

// CountOpenRefusals counts the refusals waiting for an engineer.
func (s *Service) CountOpenRefusals(ctx context.Context) (int, error) {
	n, err := s.q.CountOpenRefusals(ctx)
	return int(n), err
}

// Outstanding counts an actor's proposals and refusals that wait for a decision: the per-run
// cap that keeps a run's ack items in reach of an engineer.
func (s *Service) Outstanding(ctx context.Context, by core.Actor) (int, error) {
	a, err := s.q.CountOpenProposalsForRefuter(ctx, dbq.CountOpenProposalsForRefuterParams{Kind: by.Kind, ID: by.ID})
	if err != nil {
		return 0, err
	}
	b, err := s.q.CountOpenRefusalsForRefuter(ctx, dbq.CountOpenRefusalsForRefuterParams{Kind: by.Kind, ID: by.ID})
	if err != nil {
		return 0, err
	}
	return int(a) + int(b), nil
}

func refusedMemoryOf(r dbq.MemoryEntry) RefusedMemory {
	return RefusedMemory{
		Content: r.Content, Scope: Scope(r.Scope), ScopeRef: r.ScopeRef,
		ProposedBy: r.ProposedByName, ConfirmedBy: r.ReviewedByName, CreatedAt: r.CreatedAt,
	}
}
