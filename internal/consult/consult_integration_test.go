package consult_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"zunft/internal/codeprint"
	"zunft/internal/consult"
	"zunft/internal/core"
	"zunft/internal/egress"
	"zunft/internal/testdb"
)

type names struct {
	mu    sync.Mutex
	terms []egress.Term
}

func (n *names) Terms(context.Context) ([]egress.Term, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.terms, nil
}

type noPII struct{}

func (noPII) Find(context.Context, string) ([]egress.Finding, error) { return nil, nil }

type noCode struct{}

func (noCode) Overlap(context.Context, string) (codeprint.Match, bool, error) {
	return codeprint.Match{}, false, nil
}

const good = "We're building a per-tenant rate limiter in Go for an HTTP API, around 5k requests/s, with Redis available. Token bucket or sliding window?"

func TestConsultFlow(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	jonas, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "jonas", DisplayName: "Jonas"})
	n := &names{terms: []egress.Term{{Text: "billing-api", Source: "repository"}}}
	checker := &egress.Checker{PII: noPII{}, Names: n, Code: noCode{}, Judge: func(context.Context, string, []egress.Term) (bool, string, error) { return true, "Generic.", nil }}
	svc := consult.New(pool, checker, 2)

	// Lena's agent drafts a generic question; it waits, and Lena approves it: her agent wrote it,
	// she is the engineer who checks it (D73).
	q, err := svc.Draft(ctx, lena, consult.DraftInput{Question: good, Context: "For the billing rework.", Source: "opencode"})
	if err != nil || q.Status != "waiting" || !q.Checks.OK || !q.Mine || q.Source != "opencode" {
		t.Fatalf("draft: %+v, %v", q, err)
	}
	if q, err = svc.Approve(ctx, lena, q.ID); err != nil || q.Status != "approved" || q.ApprovedBy != "Lena" {
		t.Fatalf("approve: %+v, %v", q, err)
	}
	if _, err := svc.Answer(ctx, jonas, q.ID, "Use a token bucket.", ""); err == nil {
		t.Error("a pasted answer must name its model")
	}
	if q, err = svc.Answer(ctx, jonas, q.ID, "Use a token bucket in Redis with a Lua script.", "Claude Opus 5.5"); err != nil || q.Status != "answered" || q.AnswerModel != "Claude Opus 5.5" {
		t.Fatalf("answer: %+v, %v", q, err)
	}

	// An internal name blocks it; nobody can approve it until an edit passes the checks.
	b, err := svc.Draft(ctx, lena, consult.DraftInput{Question: "How should the Billing API limit requests per customer in Go?", Source: "opencode"})
	if err != nil || b.Status != "blocked" || b.Checks.OK {
		t.Fatalf("blocked draft: %+v, %v", b, err)
	}
	if _, err := svc.Approve(ctx, jonas, b.ID); err == nil {
		t.Error("a blocked question can't be approved")
	}
	if b, err = svc.Edit(ctx, jonas, b.ID, "How should an HTTP API written in Go limit requests per customer, with Redis available?"); err != nil || b.Status != "waiting" {
		t.Fatalf("edit: %+v, %v", b, err)
	}
	// An open question can be answered by an engineer: nothing leaves, so no model.
	if _, err := svc.Answer(ctx, jonas, b.ID, "We use a token bucket.", "Claude"); err == nil {
		t.Error("an unapproved question can't have a model's answer")
	}
	if b, err = svc.Answer(ctx, jonas, b.ID, "We use a token bucket; see the gateway's limiter.", ""); err != nil || b.Status != "answered" || b.AnswerModel != "" {
		t.Fatalf("direct answer: %+v, %v", b, err)
	}

	// The checks run again at approval: a name added since blocks it.
	r, _ := svc.Draft(ctx, lena, consult.DraftInput{Question: "What are the pitfalls of sliding-window rate limits with Redis in Go?", Source: "opencode"})
	n.mu.Lock()
	n.terms = append(n.terms, egress.Term{Text: "sliding window", Source: "manual"})
	n.mu.Unlock()
	if _, err := svc.Approve(ctx, jonas, r.ID); err == nil || !strings.Contains(err.Error(), "don't pass any more") {
		t.Errorf("approve after a new name: %v", err)
	}
	if r, _ = svc.Get(ctx, jonas, r.ID); r.Status != "blocked" {
		t.Errorf("status after the recheck: %s", r.Status)
	}
	// A new draft replaces the blocked one.
	r2, err := svc.Draft(ctx, lena, consult.DraftInput{Question: "What are the pitfalls of rate limits kept in Redis, for a Go service?", Source: "opencode", Replaces: &r.ID})
	if err != nil || r2.Status != "waiting" {
		t.Fatalf("replacement: %+v, %v", r2, err)
	}
	if r, _ = svc.Get(ctx, lena, r.ID); r.Status != "withdrawn" {
		t.Errorf("replaced draft: %s", r.Status)
	}

	// Rejecting needs a reason; only the drafter withdraws.
	if _, err := svc.Reject(ctx, jonas, r2.ID, ""); err == nil {
		t.Error("rejecting needs a reason")
	}
	if _, err := svc.Withdraw(ctx, jonas, r2.ID); err == nil {
		t.Error("only the drafter withdraws")
	}

	// The daily limit: 2 approvals in 24 hours.
	if _, err := svc.Approve(ctx, jonas, r2.ID); err != nil {
		t.Fatal(err)
	}
	l, _ := svc.Draft(ctx, lena, consult.DraftInput{Question: "How do token buckets behave under bursty traffic in a Go service?", Source: "opencode"})
	if _, err := svc.Approve(ctx, jonas, l.ID); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("over the daily limit: %v", err)
	}
	if st, _ := svc.Stats(ctx); st.Last24h != 2 || st.DailyLimit != 2 || len(st.Days) != 1 {
		t.Errorf("stats: %+v", st)
	}

	// The audit log has the exact text that was approved and the answer.
	var approved, answered int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'consult.approve' AND details->>'question' = $1),
		count(*) FILTER (WHERE action = 'consult.answer' AND details->>'model' = 'Claude Opus 5.5')
		FROM audit_log`, good).Scan(&approved, &answered); err != nil || approved != 1 || answered != 1 {
		t.Errorf("audit: approved %d, answered %d, %v", approved, answered, err)
	}
}
