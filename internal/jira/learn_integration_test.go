package jira_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/jira"
	"zunft/internal/jira/jiratest"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/secretbox"
	"zunft/internal/testdb"
)

// model answers like the internal model would: a fact for PAY-101, three for PAY-142, none for
// most; for PAY-108 a repeat of PAY-101's fact and one the issue doesn't say; it fails on PAY-104
// once.
type model struct {
	mu       sync.Mutex
	requests []string
	failed   bool
}

func (m *model) complete(_ context.Context, body []byte) ([]byte, error) {
	var req struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	user := req.Messages[1].Content
	m.mu.Lock()
	m.requests = append(m.requests, user)
	fail := strings.Contains(user, "PAY-104:") && !m.failed
	if fail {
		m.failed = true
	}
	m.mu.Unlock()
	if fail {
		return nil, errors.New("model call: 503: the gate is full")
	}
	answer := `{"facts": []}`
	switch {
	case strings.Contains(user, "PAY-101:"):
		answer = `<think>retries</think>{"facts": ["ledger-api deduplicates postings only when they carry an Idempotency-Key header, so billing-api retries to ledger-api must send one.", "too short"]}`
	case strings.Contains(user, "PAY-108:"):
		answer = `{"facts": ["ledger-api deduplicates postings only when they carry an Idempotency-Key header, so billing-api's retries must send one.", "billing-api's integration tests need the ledger stub running: ` + "`make stub-ledger`" + `."]}`
	case strings.Contains(user, "PAY-142:"):
		answer = "Here you go: {\"facts\": [\"Payouts the bank API rejects are retried at most 5 times with exponential backoff capped at 1 h, then go to manual review.\", \"Do not retry 4xx answers from the bank API except 429.\", \"third fact that is long enough to keep\", \"a fourth fact is one too many for an issue\"]}"
	}
	out, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": answer}}}})
	return out, nil
}

func TestLearn(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	fake := jiratest.New("", jiratest.Sample())
	srv := httptest.NewServer(fake)
	defer srv.Close()
	box, _ := secretbox.New(key())
	svc := jira.New(pool, jira.Config{Box: box, AllowHTTP: true}, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	m := &model{}
	l := &jira.Learner{Jira: svc, Memory: mem, Complete: m.complete}

	// Without learn_from, nothing is read.
	p, err := svc.Add(ctx, lena, jira.Input{URL: srv.URL, Key: "PAY", Token: "pat-1234567890"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := l.Learn(ctx, 50); err != nil || res.Read != 0 || len(m.requests) != 0 {
		t.Fatalf("without learn_from: %+v, %v", res, err)
	}

	// Finished since March: PAY-101 (March 10), PAY-104 (February) isn't; ten others are.
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	if p, err = svc.Update(ctx, lena, p.ID, nil, true, &from); err != nil || p.Learn.Finished != 10 || p.Learn.Read != 0 {
		t.Fatalf("learn from March: %+v, %v", p, err)
	}
	res, err := l.Learn(ctx, 50)
	if err != nil || res.Read != 10 || res.Failed != 0 || res.Proposed != 4 {
		t.Fatalf("first pass: %+v, %v", res, err)
	}
	for _, r := range m.requests {
		for _, name := range []string{"Jonas", "Lena", "Mira"} {
			if strings.Contains(r, name) {
				t.Errorf("the model saw a person's name %q:\n%s", name, r)
			}
		}
	}
	if !strings.HasPrefix(m.requests[0], "<<<ISSUE\nPAY-") || strings.Contains(m.requests[0], "KNOWN") {
		t.Errorf("first request:\n%s", m.requests[0])
	}
	review, err := mem.List(ctx, lena, memory.ViewReview, 50)
	if err != nil || len(review) != 4 {
		t.Fatalf("proposals: %+v, %v", review, err)
	}
	var fromPAY101 *memory.Entry
	for i, e := range review {
		if e.Source == "Jira PAY-101" {
			fromPAY101 = &review[i]
		}
		if e.Scope != memory.Team || e.Status != "proposed" || e.ProposedBy.Name != "Indexer" || len(e.SourceLinks) != 1 {
			t.Errorf("proposal: %+v", e)
		}
	}
	if fromPAY101 == nil || !strings.Contains(fromPAY101.Content, "Idempotency-Key") || fromPAY101.SourceLinks[0] != srv.URL+"/browse/PAY-101" {
		t.Errorf("PAY-101's fact: %+v", fromPAY101)
	}
	p, _ = svc.Get(ctx, p.ID)
	if p.Learn.Read != 10 || p.Learn.Proposed != 4 {
		t.Errorf("status: %+v", p.Learn)
	}
	// An engineer can confirm it, like any proposal.
	if _, err := mem.Confirm(ctx, lena, fromPAY101.ID); err != nil {
		t.Errorf("confirm: %v", err)
	}

	// Moving learn_from back reads the older ones. PAY-108's facts are left out: one repeats
	// PAY-101's, the other names a command PAY-108 doesn't. The model fails on PAY-104 once,
	// which is tried again after an hour.
	from = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := svc.Update(ctx, lena, p.ID, nil, true, &from); err != nil {
		t.Fatal(err)
	}
	m.requests = nil
	if res, err := l.Learn(ctx, 50); err != nil || res.Read != 1 || res.Failed != 1 || res.Proposed != 0 {
		t.Fatalf("older issues: %+v, %v", res, err)
	}
	if res, _ := l.Learn(ctx, 50); res.Read+res.Failed != 0 {
		t.Errorf("a failed issue must wait: %+v", res)
	}
	if _, err := pool.Exec(ctx, "UPDATE jira_issues SET learn_tried_at = now() - interval '2 hours' WHERE key = 'PAY-104'"); err != nil {
		t.Fatal(err)
	}
	if res, err := l.Learn(ctx, 50); err != nil || res.Read != 1 {
		t.Errorf("retry: %+v, %v", res, err)
	}

	// A reopened issue is read again when it's finished again; its fact, known by now, isn't
	// proposed twice.
	reopened := jiratest.Sample().Issues[2] // PAY-101
	reopened.Status, reopened.Category, reopened.Resolved, reopened.Updated = "Reopened", "new", nil, time.Time{}
	fake.Put("PAY", reopened)
	if _, err := svc.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	done := jiratest.Sample().Issues[2]
	now := time.Now()
	done.Resolved, done.Updated = &now, now
	fake.Put("PAY", done)
	if _, err := svc.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	m.requests = nil
	if res, err := l.Learn(ctx, 50); err != nil || res.Read != 1 || res.Proposed != 0 || len(m.requests) != 1 {
		t.Fatalf("finished again: %+v, %v", res, err)
	}
	if review, _ := mem.List(ctx, lena, memory.ViewReview, 50); len(review) != 3 {
		t.Errorf("no new proposals: %d", len(review))
	}
}

func TestGrounded(t *testing.T) {
	issue := "PAY-101: billing-api: time out ledger calls after 2 s\nEvery posting carries an {{Idempotency-Key}} header. Run make test. Rotated in Vault; see cmd/api."
	for fact, want := range map[string]bool{
		"billing-api times out calls to ledger after 2 s, e.g. under load.": true,
		"Postings carry an Idempotency-Key header.":                         true,
		"Run `make test` before committing.":                                true,
		"Run `make stub-ledger` first.":                                     false,
		"ledger-stub deduplicates postings.":                                false,
		"See PAY-117.":                                                      false,
		"billing-api needs a restart for Vault-rotated secrets.":            true,
		"Read cmd/api first.":                                               true,
		"Read cmd/server first.":                                            false,
		"billing-ledger calls carry an Idempotency-Key.":                    true, // made of the issue's words
		"Run `make test-all` first.":                                        false,
	} {
		if got := jira.Grounded(fact, issue); got != want {
			t.Errorf("Grounded(%q) = %v, want %v", fact, got, want)
		}
	}
	if !jira.Same("ledger-api deduplicates postings only with an Idempotency-Key header.", "Ledger-api deduplicates postings only when they carry an Idempotency-Key header.") {
		t.Error("a close rewording is the same fact")
	}
	if jira.Same("ledger-api deduplicates postings.", "billing-api retries payouts five times.") {
		t.Error("different facts")
	}
}
