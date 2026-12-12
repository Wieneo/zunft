package engineer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// Automatic fixes (D95): when the model has room, the Engineer works on an open finding nobody
// took on yet, on a ticket Zunft makes from it. Its change waits on the finding in the Inbox, like
// any change, until an engineer acks it.

// FixCandidate is an open finding the Engineer may fix on its own.
type FixCandidate struct {
	Finding     uuid.UUID
	Repo        uuid.UUID
	Category    string // the Auditor's category, e.g. "reliability"
	Severity    string
	Title       string
	Explanation string
	Fix         string
	Where       []string // "path:line: label"
	// Judgement is the status of the Compactor's newest judgement of it, "" without one.
	Judgement string
}

var fixActor = core.Actor{Kind: "system", ID: "fixer", Name: "Zunft"}

// fixLockKey identifies the advisory lock that serialises starting automatic fixes.
const fixLockKey int64 = 0x7a756e6674666978 // "zunftfix"

// FixCandidates lists the findings the Engineer may fix on its own: new, high or medium, from
// the Auditor, with no ticket made from them and no "handled elsewhere" waiting; the most severe
// and oldest first.
func (s *Service) FixCandidates(ctx context.Context, limit int) ([]FixCandidate, error) {
	rows, err := s.q.FixCandidates(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	out := make([]FixCandidate, len(rows))
	for i, r := range rows {
		var ev []struct {
			Label string `json:"label"`
			Path  string `json:"path"`
			Line  int    `json:"line"`
		}
		_ = json.Unmarshal(r.Evidence, &ev)
		c := FixCandidate{
			Finding: r.ID, Repo: r.RepoID, Category: strings.TrimPrefix(r.Detector, "auditor:"), Severity: r.Severity,
			Title: r.Title, Explanation: r.Explanation, Fix: r.Fix, Judgement: r.Judgement,
		}
		for _, e := range ev {
			if e.Path == "" {
				continue
			}
			at := e.Path
			if e.Line > 0 {
				at = fmt.Sprintf("%s:%d", e.Path, e.Line)
			}
			if e.Label != "" && !strings.Contains(e.Label, e.Path) {
				at += ": " + e.Label
			}
			c.Where = append(c.Where, at)
		}
		out[i] = c
	}
	return out, nil
}

// StartFix makes a ticket from a finding and starts the Engineer on it. It starts nothing when
// the Engineer is off, parallel fixes run already, or the finding has a ticket by now, and
// reports whether it started one.
func (s *Service) StartFix(ctx context.Context, c FixCandidate, parallel int) (bool, error) {
	if !s.runs.RoleOn(runs.RoleEngineer) || parallel <= 0 {
		return false, nil
	}
	started := false
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockAuditStarts(ctx, fixLockKey); err != nil {
			return err
		}
		if n, err := q.RunningFixes(ctx); err != nil || int(n) >= parallel {
			return err
		}
		if taken, err := q.FindingHasWorkItem(ctx, &c.Finding); err != nil || taken {
			return err
		}
		repo, err := q.GetRepo(ctx, c.Repo)
		if err != nil {
			return core.NotFound(err)
		}
		// The fix is a case of its own, from the finding (D101).
		kase, err := q.InsertCase(ctx, dbq.InsertCaseParams{Kind: "finding", Title: fixTitle(c.Title), FindingID: &c.Finding})
		if err != nil {
			return err
		}
		wi, err := q.InsertWorkItem(ctx, dbq.InsertWorkItemParams{
			RepoID: repo.ID, Title: fixTitle(c.Title), Description: fixDescription(c), Base: repo.DefaultBranch, FindingID: &c.Finding, CaseID: kase.ID,
		})
		if err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, fixActor, "work_item.create", wi.ID.String(), map[string]any{"repo": repo.Name, "finding": c.Finding}); err != nil {
			return err
		}
		if _, err := s.QueueEngineer(ctx, tx, q, nil, fixActor, wi); err != nil {
			return err
		}
		started = true
		return nil
	})
	return started, err
}

// fixTitle is a ticket's title from a finding's: at most 200 bytes.
func fixTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if len(title) <= 200 {
		return title
	}
	for len(title) > 197 {
		_, size := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-size]
	}
	return title + "…"
}

// fixDescription is what the Engineer reads about the finding: what's wrong, how to fix it,
// where, and that it may say the finding doesn't hold instead of changing anything.
func fixDescription(c FixCandidate) string {
	parts := []string{strings.TrimSpace(c.Explanation)}
	if f := strings.TrimSpace(c.Fix); f != "" {
		parts = append(parts, "How to fix it: "+f)
	}
	if len(c.Where) > 0 {
		parts = append(parts, "Where:\n- "+strings.Join(c.Where, "\n- "))
	}
	parts = append(parts, fmt.Sprintf("Zunft made this ticket on its own from the Auditor's finding (%s, %s), "+
		"because the model had room. An engineer reviews your change before anything is pushed. "+
		"If the finding doesn't hold, or fixing it needs a decision, change nothing and say why.", c.Severity, c.Category))
	out := strings.Join(parts, "\n\n")
	if r := []rune(out); len(r) > 19000 {
		out = string(r[:19000]) + "…"
	}
	return out
}
