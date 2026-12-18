package findings

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
)

// Judgement is what the Compactor (D90) found about a finding, against the repositories related
// to its own: it holds, it's handled in one of them (Evidence: the file and line, checked by
// Zunft), or it couldn't tell. "Handled elsewhere" waits for an engineer.
type Judgement struct {
	ID        uuid.UUID  `json:"id"`
	FindingID uuid.UUID  `json:"findingId"`
	Verdict   string     `json:"verdict" enum:"holds,elsewhere,unsure"`
	Reason    string     `json:"reason"`
	Evidence  *Evidence  `json:"evidence,omitempty"`
	Status    string     `json:"status" enum:"pending,accepted,kept,noted" doc:"pending: handled elsewhere, waiting for an engineer; accepted: the finding was dismissed; kept: an engineer said it holds; noted: holds or unsure"`
	CreatedAt time.Time  `json:"createdAt"`
	DecidedAt *time.Time `json:"decidedAt,omitempty"`
	// ContextKey names the neighbourhood it was made in; a finding is checked again only when
	// it changes, and one an engineer kept only when asked to (D94).
	ContextKey string `json:"-"`
}

// NewJudgement is a judgement to store, its evidence checked already.
type NewJudgement struct {
	FindingID    uuid.UUID
	CompactionID uuid.UUID
	Verdict      string
	Reason       string
	Evidence     *Evidence
	ContextKey   string
}

func judgementFrom(j dbq.FindingJudgement) Judgement {
	out := Judgement{
		ID: j.ID, FindingID: j.FindingID, Verdict: j.Verdict, Reason: j.Reason, Status: j.Status,
		CreatedAt: j.CreatedAt, DecidedAt: j.DecidedAt, ContextKey: j.ContextKey,
	}
	if len(j.Evidence) > 0 && string(j.Evidence) != "null" {
		var ev Evidence
		if json.Unmarshal(j.Evidence, &ev) == nil {
			out.Evidence = &ev
		}
	}
	return out
}

// AddJudgement stores a judgement: "handled elsewhere" waits for an engineer, the others are noted.
func (s *Store) AddJudgement(ctx context.Context, j NewJudgement) error {
	status := "noted"
	if j.Verdict == "elsewhere" {
		status = "pending"
	}
	var ev []byte
	if j.Evidence != nil {
		ev, _ = json.Marshal(j.Evidence)
	}
	_, err := s.q.InsertJudgement(ctx, dbq.InsertJudgementParams{
		FindingID: j.FindingID, CompactionID: &j.CompactionID, Verdict: j.Verdict, Reason: j.Reason,
		Evidence: ev, ContextKey: j.ContextKey, Status: status,
	})
	return err
}

// LatestJudgements returns each finding's newest judgement, by finding.
func (s *Store) LatestJudgements(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Judgement, error) {
	out := map[uuid.UUID]Judgement{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.LatestJudgements(ctx, ids)
	for _, j := range rows {
		out[j.FindingID] = judgementFrom(j)
	}
	return out, err
}

// withJudgements adds each finding's newest judgement (D90) and newest ticket (D95).
func (s *Store) withJudgements(ctx context.Context, fs []Finding) error {
	ids := make([]uuid.UUID, len(fs))
	for i, f := range fs {
		ids[i] = f.ID
	}
	latest, err := s.LatestJudgements(ctx, ids)
	if err != nil {
		return err
	}
	for i := range fs {
		if j, ok := latest[fs[i].ID]; ok {
			fs[i].Judgement = &j
		}
	}
	// The tickets made from them (D95).
	tasks, err := s.q.FindingTasks(ctx, ids)
	if err != nil {
		return err
	}
	byFinding := map[uuid.UUID]Task{}
	for _, t := range tasks {
		byFinding[t.FindingID] = Task{ID: t.ID, Title: t.Title, Automatic: t.Automatic, RunStatus: enum.RunStatus(t.RunStatus), ChangeWaits: t.ChangeWaits}
	}
	for i := range fs {
		if t, ok := byFinding[fs[i].ID]; ok {
			fs[i].Task = &t
		}
	}
	return nil
}

// PendingJudgement is a "handled elsewhere" waiting for an engineer, with its finding.
type PendingJudgement struct {
	Judgement Judgement `json:"judgement"`
	Finding   Finding   `json:"finding"`
}

// Pending lists the "handled elsewhere" judgements of open findings that wait for an engineer.
func (s *Store) Pending(ctx context.Context) ([]PendingJudgement, error) {
	rows, err := s.q.PendingJudgements(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PendingJudgement, 0, len(rows))
	for _, j := range rows {
		f, err := s.Get(ctx, j.FindingID)
		if err != nil {
			return nil, err
		}
		out = append(out, PendingJudgement{Judgement: judgementFrom(j), Finding: f})
	}
	return out, nil
}

// AcceptJudgement agrees that a finding is handled elsewhere: it's dismissed, with the
// Compactor's reason and evidence as the reason, which the next audit reads (D88). Both happen
// in one transaction, or neither does.
func (s *Store) AcceptJudgement(ctx context.Context, by core.User, id uuid.UUID) (Finding, error) {
	var finding uuid.UUID
	err := s.decideJudgement(ctx, by, id, "accepted", func(q *dbq.Queries, j Judgement) error {
		reason := "Handled elsewhere: " + j.Reason
		if j.Evidence != nil {
			reason = fmt.Sprintf("Handled in %s (%s:%d): %s", j.Evidence.Repo, j.Evidence.Path, j.Evidence.Line, j.Reason)
		}
		if r := []rune(strings.TrimSpace(reason)); len(r) > 1000 {
			reason = string(r[:999]) + "…"
		}
		finding = j.FindingID
		return decide(ctx, q, by, j.FindingID, enum.FindingDismissed, reason)
	})
	if err != nil {
		return Finding{}, err
	}
	return s.Get(ctx, finding)
}

// KeepJudgement says the finding holds after all. The Compactor checks it again only when asked
// to, and doesn't propose the place the engineer rejected again (D94).
func (s *Store) KeepJudgement(ctx context.Context, by core.User, id uuid.UUID) error {
	return s.decideJudgement(ctx, by, id, "kept", nil)
}

// decideJudgement decides a judgement that waits, and every other of its finding that waits the
// same way, then runs then in the same transaction.
func (s *Store) decideJudgement(ctx context.Context, by core.User, id uuid.UUID, status string, then func(q *dbq.Queries, j Judgement) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		rows, err := q.DecideJudgement(ctx, dbq.DecideJudgementParams{ID: id, Status: status, DecidedBy: &by.ID})
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(j dbq.FindingJudgement) bool { return j.ID == id })
		if i < 0 {
			return core.Invalid("This judgement doesn't wait for a decision.")
		}
		j := judgementFrom(rows[i])
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "judgement."+status, id.String(), map[string]any{"finding": j.FindingID, "settled": len(rows)}); err != nil {
			return err
		}
		if then == nil {
			return nil
		}
		return then(q, j)
	})
}

// Kept returns, for each of these findings an engineer kept, the evidence of the "handled
// elsewhere" judgements they rejected. A finding that isn't in it was never kept.
func (s *Store) Kept(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]Evidence, error) {
	out := map[uuid.UUID][]Evidence{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.KeptJudgements(ctx, ids)
	for _, r := range rows {
		j := judgementFrom(r)
		ev := out[j.FindingID]
		if j.Evidence != nil {
			ev = append(ev, *j.Evidence)
		}
		out[j.FindingID] = ev // in the map even without evidence
	}
	return out, err
}
