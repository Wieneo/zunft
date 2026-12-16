// Package consult handles consults (egress.md): generic questions an agent wants to ask an
// external model. Agents draft them: engineers' laptop agents now, agent runs later; engineers ask
// generic questions from their own seat and need no consult. The automatic checks run on every
// version of the question; an engineer approves it and sends exactly that text to a model, then
// pastes the answer back, which is stored as untrusted input. Or an engineer answers it directly,
// and nothing leaves. Zunft itself never talks to a model provider. Every step goes into the audit
// log with the full text.
package consult

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/egress"
)

type Consult struct {
	ID       uuid.UUID `json:"id"`
	Question string    `json:"question" doc:"The outbound text, exactly as checked"`
	Context  string    `json:"context" doc:"Why it's asked, for the team; never sent"`
	Status   string    `json:"status" enum:"blocked,waiting,approved,answered,rejected,withdrawn"`
	// Checks are the automatic checks' result for the current question.
	Checks egress.Result `json:"checks"`
	// DraftedBy is the engineer whose agent drafted it; Source names the agent, e.g. "opencode".
	DraftedBy string `json:"draftedBy"`
	Source    string `json:"source" doc:"The agent that drafted it, e.g. “opencode”"`
	// Mine: drafted by the viewer's agent; the viewer can withdraw it.
	Mine        bool       `json:"mine"`
	ApprovedBy  string     `json:"approvedBy"`
	ApprovedAt  *time.Time `json:"approvedAt"`
	Answer      string     `json:"answer" doc:"Untrusted input when a model answered"`
	AnswerModel string     `json:"answerModel" doc:"The model that answered; empty when an engineer answered"`
	AnsweredBy  string     `json:"answeredBy"`
	AnsweredAt  *time.Time `json:"answeredAt"`
	Reason      string     `json:"reason" doc:"Why it was rejected or withdrawn"`
	DecidedBy   string     `json:"decidedBy"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

// Day is how many consults were approved on a day: what left the company.
type Day struct {
	Day      time.Time `json:"day"`
	Approved int       `json:"approved"`
}

type Stats struct {
	Days       []Day `json:"days"`
	Last24h    int   `json:"last24h"`
	DailyLimit int   `json:"dailyLimit"`
}

type Service struct {
	pool    *pgxpool.Pool
	q       *dbq.Queries
	checker *egress.Checker
	// DailyLimit is how many consults the team may approve in 24 hours (aggregation risk).
	dailyLimit int
}

func New(pool *pgxpool.Pool, checker *egress.Checker, dailyLimit int) *Service {
	return &Service{pool: pool, q: dbq.New(pool), checker: checker, dailyLimit: max(dailyLimit, 1)}
}

const (
	maxContext = 2000
	maxAnswer  = 50000
	maxModel   = 100
	maxReason  = 1000
)

type DraftInput struct {
	Question string
	Context  string
	Source   string
	// Replaces is an earlier draft of the same drafter that this one supersedes, e.g. after the
	// checks blocked it; it's withdrawn.
	Replaces *uuid.UUID
}

// Draft stores a question with its checks' result: waiting for an engineer, or blocked.
func (s *Service) Draft(ctx context.Context, by core.User, in DraftInput) (Consult, error) {
	in.Question, in.Context = strings.TrimSpace(in.Question), strings.TrimSpace(in.Context)
	if len(in.Context) > maxContext {
		return Consult{}, core.Invalid(fmt.Sprintf("The context must be at most %d characters.", maxContext))
	}
	if in.Question == "" {
		return Consult{}, core.Invalid("Write the question.")
	}
	res := s.checker.Question(ctx, in.Question)
	checks, _ := json.Marshal(res)
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		c, err := q.InsertConsult(ctx, dbq.InsertConsultParams{
			Question: in.Question, Context: in.Context, Status: status(res), Checks: checks, DraftedBy: &by.ID, Source: in.Source,
		})
		if err != nil {
			return err
		}
		id = c.ID
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "consult.draft", c.ID.String(), map[string]any{
			"question": c.Question, "checks": res, "status": c.Status, "source": in.Source,
		}); err != nil {
			return err
		}
		if in.Replaces != nil {
			old, err := q.LockConsult(ctx, *in.Replaces)
			if err != nil {
				return notFound(err)
			}
			if old.DraftedBy == nil || *old.DraftedBy != by.ID || (old.Status != "blocked" && old.Status != "waiting") {
				return core.Invalid("Only your own draft that is still open can be replaced.")
			}
			if _, err := q.CloseConsult(ctx, dbq.CloseConsultParams{ID: old.ID, Status: "withdrawn", Reason: "Replaced by a new draft.", DecidedBy: &by.ID}); err != nil {
				return err
			}
			return core.WriteAudit(ctx, q, core.UserActor(by), "consult.withdraw", old.ID.String(), map[string]any{"replacedBy": c.ID.String()})
		}
		return nil
	})
	if err != nil {
		return Consult{}, err
	}
	return s.Get(ctx, by, id)
}

func status(res egress.Result) string {
	if res.OK {
		return "waiting"
	}
	return "blocked"
}

// Edit changes an open question; the checks run again.
func (s *Service) Edit(ctx context.Context, by core.User, id uuid.UUID, question string) (Consult, error) {
	question = strings.TrimSpace(question)
	res := s.checker.Question(ctx, question)
	checks, _ := json.Marshal(res)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		c, err := q.LockConsult(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if c.Status != "blocked" && c.Status != "waiting" {
			return core.Invalid("Only an open consult can be edited.")
		}
		if _, err := q.EditConsult(ctx, dbq.EditConsultParams{ID: id, Question: question, Status: status(res), Checks: checks}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "consult.edit", id.String(), map[string]any{
			"before": c.Question, "question": question, "checks": res,
		})
	})
	if err != nil {
		return Consult{}, err
	}
	return s.Get(ctx, by, id)
}

// Approve lets the approver send the question. The checks run once more first, against today's
// internal names and code. Any engineer approves, the one whose agent drafted it included: the
// agent wrote the text, the engineer is the human who checks it (D73).
func (s *Service) Approve(ctx context.Context, by core.User, id uuid.UUID) (Consult, error) {
	c, err := s.q.GetConsult(ctx, id)
	if err != nil {
		return Consult{}, notFound(err)
	}
	if c.Status != "waiting" {
		return Consult{}, core.Invalid("Only a consult whose checks passed and that waits for an engineer can be approved.")
	}
	res := s.checker.Question(ctx, c.Question)
	checks, _ := json.Marshal(res)
	var refused error
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		now, err := q.LockConsult(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if now.Status != "waiting" || now.Question != c.Question {
			return core.Invalid("The consult changed meanwhile; look at it again.")
		}
		if !res.OK {
			if _, err := q.EditConsult(ctx, dbq.EditConsultParams{ID: id, Question: c.Question, Status: "blocked", Checks: checks}); err != nil {
				return err
			}
			refused = core.Invalid("The checks don't pass any more: " + res.Reason())
			return core.WriteAudit(ctx, q, core.UserActor(by), "consult.recheck", id.String(), map[string]any{"checks": res})
		}
		n, err := q.CountApprovedSince(ctx, time.Now().Add(-24*time.Hour))
		if err != nil {
			return err
		}
		if int(n) >= s.dailyLimit {
			return core.Invalid(fmt.Sprintf("The team approved %d consults in the last 24 hours, its limit. The limit keeps many harmless questions from adding up to a picture of our plans.", n))
		}
		if _, err := q.EditConsult(ctx, dbq.EditConsultParams{ID: id, Question: c.Question, Status: "waiting", Checks: checks}); err != nil {
			return err
		}
		if _, err := q.ApproveConsult(ctx, dbq.ApproveConsultParams{ID: id, ApprovedBy: &by.ID}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "consult.approve", id.String(), map[string]any{"question": c.Question, "checks": res})
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return Consult{}, err
	}
	return s.Get(ctx, by, id)
}

// Answer records an answer: the external model's, pasted back after an approval (model names
// it), or an engineer's own for an open question (model empty), with which nothing left.
func (s *Service) Answer(ctx context.Context, by core.User, id uuid.UUID, answer, model string) (Consult, error) {
	answer, model = strings.TrimSpace(answer), strings.TrimSpace(model)
	switch {
	case answer == "" || len(answer) > maxAnswer:
		return Consult{}, core.Invalid(fmt.Sprintf("The answer must be 1 to %d characters.", maxAnswer))
	case len(model) > maxModel:
		return Consult{}, core.Invalid("Name the model in at most 100 characters.")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		c, err := q.LockConsult(ctx, id)
		if err != nil {
			return notFound(err)
		}
		switch {
		case c.Status == "approved" && model == "":
			return core.Invalid("Name the model that answered.")
		case c.Status == "approved":
		case (c.Status == "waiting" || c.Status == "blocked") && model != "":
			return core.Invalid("The question wasn't approved, so no model may have answered it. Answer it yourself, or approve it first.")
		case c.Status == "waiting" || c.Status == "blocked":
		default:
			return core.Invalid("This consult can't be answered any more.")
		}
		if _, err := q.AnswerConsult(ctx, dbq.AnswerConsultParams{ID: id, Answer: answer, AnswerModel: model, AnsweredBy: &by.ID}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "consult.answer", id.String(), map[string]any{"model": model, "answer": answer})
	})
	if err != nil {
		return Consult{}, err
	}
	return s.Get(ctx, by, id)
}

// Reject closes an open question with a reason; Withdraw is the engineer whose agent drafted it
// taking it back.
func (s *Service) Reject(ctx context.Context, by core.User, id uuid.UUID, reason string) (Consult, error) {
	return s.close(ctx, by, id, "rejected", reason)
}

func (s *Service) Withdraw(ctx context.Context, by core.User, id uuid.UUID) (Consult, error) {
	return s.close(ctx, by, id, "withdrawn", "")
}

func (s *Service) close(ctx context.Context, by core.User, id uuid.UUID, to, reason string) (Consult, error) {
	reason = strings.TrimSpace(reason)
	if to == "rejected" && (reason == "" || len(reason) > maxReason) {
		return Consult{}, core.Invalid("Rejecting needs a reason of 1 to 1000 characters.")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		c, err := q.LockConsult(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if c.Status != "blocked" && c.Status != "waiting" {
			return core.Invalid("Only an open consult can be closed.")
		}
		if to == "withdrawn" && (c.DraftedBy == nil || *c.DraftedBy != by.ID) {
			return core.Forbidden("Only the engineer whose agent drafted a consult can withdraw it; reject it instead.")
		}
		if _, err := q.CloseConsult(ctx, dbq.CloseConsultParams{ID: id, Status: to, Reason: reason, DecidedBy: &by.ID}); err != nil {
			return err
		}
		action := map[string]string{"rejected": "consult.reject", "withdrawn": "consult.withdraw"}[to]
		return core.WriteAudit(ctx, q, core.UserActor(by), action, id.String(), map[string]any{"reason": reason})
	})
	if err != nil {
		return Consult{}, err
	}
	return s.Get(ctx, by, id)
}

func (s *Service) Get(ctx context.Context, viewer core.User, id uuid.UUID) (Consult, error) {
	c, err := s.q.GetConsult(ctx, id)
	if err != nil {
		return Consult{}, notFound(err)
	}
	return s.from(ctx, viewer, c), nil
}

// List returns consults, newest first; status "" lists all.
func (s *Service) List(ctx context.Context, viewer core.User, status string, limit int) ([]Consult, error) {
	var st *string
	if status != "" {
		st = &status
	}
	rows, err := s.q.ListConsults(ctx, dbq.ListConsultsParams{Status: st, MaxRows: int32(min(max(limit, 1), 500))})
	out := make([]Consult, len(rows))
	for i, c := range rows {
		out[i] = s.from(ctx, viewer, c)
	}
	return out, err
}

func (s *Service) Stats(ctx context.Context) (Stats, error) {
	days, err := s.q.ConsultsPerDay(ctx)
	if err != nil {
		return Stats{}, err
	}
	n, err := s.q.CountApprovedSince(ctx, time.Now().Add(-24*time.Hour))
	out := Stats{Days: make([]Day, len(days)), Last24h: int(n), DailyLimit: s.dailyLimit}
	for i, d := range days {
		out.Days[i] = Day{Day: d.Day, Approved: int(d.Approved)}
	}
	return out, err
}

// ToHandle counts the consults that wait for an engineer: open, or approved and not answered.
func (s *Service) ToHandle(ctx context.Context) (int, error) {
	n, err := s.q.CountConsultsToHandle(ctx)
	return int(n), err
}

func (s *Service) from(ctx context.Context, viewer core.User, c dbq.Consult) Consult {
	out := Consult{
		ID: c.ID, Question: c.Question, Context: c.Context, Status: c.Status, Source: c.Source,
		ApprovedAt: c.ApprovedAt, Answer: c.Answer, AnswerModel: c.AnswerModel, AnsweredAt: c.AnsweredAt,
		Reason: c.Reason, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		Mine: c.DraftedBy != nil && *c.DraftedBy == viewer.ID,
	}
	_ = json.Unmarshal(c.Checks, &out.Checks)
	if out.Checks.Checks == nil {
		out.Checks.Checks = []egress.CheckOutcome{}
	}
	name := func(id *uuid.UUID) string {
		if id == nil {
			return ""
		}
		if u, err := s.q.GetUser(ctx, *id); err == nil {
			return u.DisplayName
		}
		return ""
	}
	out.DraftedBy, out.ApprovedBy, out.AnsweredBy, out.DecidedBy = name(c.DraftedBy), name(c.ApprovedBy), name(c.AnsweredBy), name(c.DecidedBy)
	return out
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	return err
}
