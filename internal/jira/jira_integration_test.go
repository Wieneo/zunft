package jira_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/jira"
	"zunft/internal/jira/jiratest"
	"zunft/internal/secretbox"
	"zunft/internal/testdb"
)

type queue struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

func (q *queue) EnqueueJiraSync(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ids = append(q.ids, id)
	return nil
}

func key() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

func TestJira(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	fake := jiratest.New("pat-good-1234567890", jiratest.Sample())
	srv := httptest.NewServer(fake)
	defer srv.Close()
	box, _ := secretbox.New(key())
	qu := &queue{}
	svc := jira.New(pool, jira.Config{Box: box, Queue: qu, AllowHTTP: true}, slog.Default())

	// Refused before anything is stored: a wrong token, an unknown project, http without
	// AllowHTTP, no token.
	for _, in := range []jira.Input{
		{URL: srv.URL, Key: "PAY", Token: "wrong"},
		{URL: srv.URL, Key: "NOPE", Token: "pat-good-1234567890"},
		{URL: srv.URL, Key: "pay-1", Token: "pat-good-1234567890"},
		{URL: srv.URL, Key: "PAY", Token: ""},
	} {
		if _, err := svc.Add(ctx, lena, in); err == nil {
			t.Errorf("Add(%+v) must fail", in)
		}
	}
	strict := jira.New(pool, jira.Config{Box: box, Queue: qu}, slog.Default())
	if _, err := strict.Add(ctx, lena, jira.Input{URL: srv.URL, Key: "PAY", Token: "pat-good-1234567890"}); err == nil {
		t.Error("an http server must be refused unless allowed")
	}

	learn := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	p, err := svc.Add(ctx, lena, jira.Input{URL: srv.URL + "/", Key: " pay ", Token: "pat-good-1234567890", LearnFrom: &learn})
	if err != nil {
		t.Fatal(err)
	}
	if p.Key != "PAY" || p.Name != "Payments" || p.URL != srv.URL || p.TokenHint != "…7890" || len(p.Components) != 2 || len(qu.ids) != 1 {
		t.Fatalf("added: %+v, queued %v", p, qu.ids)
	}
	if _, err := svc.Add(ctx, lena, jira.Input{URL: srv.URL, Key: "PAY", Token: "pat-good-1234567890"}); err == nil {
		t.Error("the same project twice must be refused")
	}

	// The first poll lists everything.
	res, err := svc.Sync(ctx, p.ID)
	if err != nil || !res.Full || res.Updated != len(jiratest.Sample().Issues) {
		t.Fatalf("first poll: %+v, %v", res, err)
	}
	p, _ = svc.Get(ctx, p.ID)
	if p.Issues != res.Updated || p.Done != 12 || p.SyncedAt == nil || p.SyncError != "" {
		t.Errorf("after the first poll: %+v", p)
	}
	is, err := svc.Issue(ctx, "pay-101")
	if err != nil || is.Status != "Done" || is.StatusCategory != "done" || is.Epic != "PAY-1" || len(is.Comments) != 2 ||
		is.Comments[0].Author != "Jonas Weber" || len(is.Links) != 1 || is.Links[0].Key != "PAY-117" ||
		is.Links[0].Summary != "Idempotency for invoice creation" || is.Resolved == nil || is.URL != srv.URL+"/browse/PAY-101" {
		t.Fatalf("issue: %+v, %v", is, err)
	}
	if sub, _ := svc.Issue(ctx, "PAY-145"); sub.Parent != "PAY-117" || sub.StatusCategory != "new" {
		t.Errorf("sub-task: %+v", sub)
	}
	text := is.Text(4000)
	for _, want := range []string{"PAY-101: billing-api: time out ledger calls after 2 s", "Epic: PAY-1", "\nLink: relates to PAY-117", "Idempotency-Key", "Comments:"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if short := is.Text(600); len(short) > 1200 || !strings.Contains(short, "PAY-101") {
		t.Errorf("a short text: %d characters:\n%s", len(short), short)
	}

	// Search by words in the description and comments, by key, and without words.
	for q, want := range map[string]string{"double postings": "PAY-101", "rounding per line": "PAY-104", "pay-150": "PAY-150", "NetworkPolicy namespace": "PAY-108"} {
		hits, err := svc.Search(ctx, q, nil, 5)
		if err != nil || len(hits) == 0 || hits[0].Key != want {
			t.Errorf("search %q: %+v, %v", q, hits, err)
		}
	}
	if hits, _ := svc.Search(ctx, "", &p.ID, 3); len(hits) != 3 || hits[0].Key != "PAY-145" {
		t.Errorf("newest: %+v", hits)
	}
	if hits, _ := svc.Search(ctx, "kubernetes operator upgrade", nil, 5); len(hits) != 0 {
		t.Errorf("unrelated: %+v", hits)
	}

	// The next poll asks only for what changed since, relative to Jira's clock.
	reopened := jiratest.Sample().Issues[3] // PAY-104
	reopened.Status, reopened.Category, reopened.Resolution, reopened.Resolved, reopened.Updated = "Reopened", "new", "", nil, time.Time{}
	fake.Put("PAY", reopened)
	fake.Put("PAY", jiratest.Issue{ID: "10160", Key: "PAY-160", Type: "Bug", Status: "To Do", Category: "new", Summary: "Refunds lose their reference", Created: time.Now()})
	res, err = svc.Sync(ctx, p.ID)
	// The newest issue seen comes again (the window includes its update), the rest don't.
	if err != nil || res.Full || res.Updated < 2 || res.Updated > 3 {
		t.Fatalf("incremental poll: %+v, %v", res, err)
	}
	if last := fake.Searches[len(fake.Searches)-1]; !strings.Contains(last, "updated >= -") || !strings.Contains(last, `project = "PAY"`) {
		t.Errorf("incremental JQL: %s", last)
	}
	if r, _ := svc.Issue(ctx, "PAY-104"); r.StatusCategory != "new" || r.Resolved != nil {
		t.Errorf("reopened: %+v", r)
	}

	// A deleted issue goes at the daily full listing.
	fake.Delete("PAY", "PAY-160")
	if _, err := pool.Exec(ctx, "UPDATE jira_projects SET reconciled_at = now() - interval '25 hours'"); err != nil {
		t.Fatal(err)
	}
	if res, err := svc.Sync(ctx, p.ID); err != nil || !res.Full || res.Deleted != 1 {
		t.Fatalf("full poll: %+v, %v", res, err)
	}
	if _, err := svc.Issue(ctx, "PAY-160"); err == nil {
		t.Error("a deleted issue must go")
	}

	// A token Jira no longer accepts: the error is on the project, the issues stay.
	fake.Token = "pat-rotated-1234567890"
	if _, err := svc.Sync(ctx, p.ID); err == nil {
		t.Error("a poll with a revoked token must fail")
	}
	p, _ = svc.Get(ctx, p.ID)
	if !strings.Contains(p.SyncError, "401") || p.Issues == 0 {
		t.Errorf("after a failed poll: %+v", p)
	}
	tok := "pat-rotated-1234567890"
	if p, err = svc.Update(ctx, lena, p.ID, &tok, false, nil); err != nil || p.TokenHint != "…7890" {
		t.Fatalf("new token: %+v, %v", p, err)
	}
	if _, err := svc.Sync(ctx, p.ID); err != nil {
		t.Errorf("poll with the new token: %v", err)
	}
	if p, _ = svc.Get(ctx, p.ID); p.SyncError != "" {
		t.Errorf("the error must clear: %+v", p)
	}

	// Keys in text, each once.
	if got := jira.KeysIn("fix/PAY-101-timeouts", "See PAY-101 and PAY-117; not pay-3 or UTF8"); strings.Join(got, ",") != "PAY-101,PAY-117" {
		t.Errorf("keys: %v", got)
	}
	refs, err := svc.Refs(ctx, []string{"PAY-101", "PAY-999"})
	if err != nil || len(refs) != 1 || refs[0].Summary == "" {
		t.Errorf("refs: %+v, %v", refs, err)
	}

	// Removing forgets the issues.
	if err := svc.Remove(ctx, lena, p.ID); err != nil {
		t.Fatal(err)
	}
	if hits, _ := svc.Search(ctx, "double postings", nil, 5); len(hits) != 0 {
		t.Errorf("after removing: %+v", hits)
	}
}
