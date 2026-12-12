package core

import (
	"context"
	"encoding/json"
	"time"

	"zunft/internal/db/dbq"
)

// Actor is who did something: a person, an agent run, or Zunft itself.
type Actor struct {
	Kind string // "user", "agent" or "system"
	ID   string
	Name string
}

func UserActor(u User) Actor { return Actor{Kind: "user", ID: u.ID.String(), Name: u.DisplayName} }

func SystemActor() Actor { return Actor{Kind: "system", Name: "Zunft"} }

// GitHubActor is GitHub as the one who did something: what a webhook reports.
func GitHubActor() Actor { return Actor{Kind: "system", ID: "github", Name: "GitHub"} }

type AuditEntry struct {
	ID        int64          `json:"id"`
	At        time.Time      `json:"at"`
	ActorKind string         `json:"actorKind" enum:"user,agent,system"`
	ActorID   string         `json:"actorId"`
	ActorName string         `json:"actorName"`
	Action    string         `json:"action"`
	Target    string         `json:"target"`
	Details   map[string]any `json:"details"`
}

// Audit records an action in the append-only audit log.
func (c *Core) Audit(ctx context.Context, a Actor, action, target string, details map[string]any) error {
	return WriteAudit(ctx, c.q, a, action, target, details)
}

// WriteAudit records an action with the given queries, e.g. inside a transaction together with
// the change it describes.
func WriteAudit(ctx context.Context, q *dbq.Queries, a Actor, action, target string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return q.InsertAudit(ctx, dbq.InsertAuditParams{
		ActorKind: a.Kind, ActorID: a.ID, ActorName: a.Name,
		Action: action, Target: target, Details: raw,
	})
}

// AuditPage is one page of the audit log, newest first.
type AuditPage struct {
	Entries []AuditEntry `json:"entries"`
	// ID to pass as `before` for the next page; empty when there are no more entries.
	Next *int64 `json:"next,omitempty"`
}

// ListAudit returns up to limit entries older than before (0: start at the newest).
func (c *Core) ListAudit(ctx context.Context, limit int, before int64) (AuditPage, error) {
	limit = min(max(limit, 1), 200)
	var beforeID *int64
	if before > 0 {
		beforeID = &before
	}
	rows, err := c.q.ListAudit(ctx, dbq.ListAuditParams{BeforeID: beforeID, MaxRows: int32(limit) + 1})
	if err != nil {
		return AuditPage{}, err
	}
	page := AuditPage{Entries: make([]AuditEntry, 0, min(len(rows), limit))}
	for i, r := range rows {
		if i == limit {
			next := page.Entries[limit-1].ID
			page.Next = &next
			break
		}
		details := map[string]any{}
		_ = json.Unmarshal(r.Details, &details)
		page.Entries = append(page.Entries, AuditEntry{
			ID: r.ID, At: r.At, ActorKind: r.ActorKind, ActorID: r.ActorID, ActorName: r.ActorName,
			Action: r.Action, Target: r.Target, Details: details,
		})
	}
	return page, nil
}
