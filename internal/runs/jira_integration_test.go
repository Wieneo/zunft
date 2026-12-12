package runs_test

import (
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"zunft/internal/jira"
	"zunft/internal/jira/jiratest"
	"zunft/internal/secretbox"
)

// A run's briefing carries the Jira issues its change mentions, and points at search_jira once a
// project is connected.
func TestBriefingJiraIssues(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	box, _ := secretbox.New(base64.StdEncoding.EncodeToString(k))
	js := jira.New(e.pool, jira.Config{Box: box, AllowHTTP: true}, slog.Default())
	e.svc.Runs.WithJira(js)

	// No project connected: the briefing says nothing of Jira.
	rr := e.request(t)
	run, _, err := e.svc.Runs.Start(ctx, rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := e.svc.Runs.Briefing(ctx, run); strings.Contains(b.Prompt, "search_jira") || strings.Contains(b.Prompt, "Jira issues") {
		t.Errorf("without Jira:\n%s", b.Prompt)
	}

	fake := httptest.NewServer(jiratest.New("", jiratest.Sample()))
	t.Cleanup(fake.Close)
	p, err := js.Add(ctx, e.user, jira.Input{URL: fake.URL, Key: "PAY", Token: "pat-1234567890"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Sync(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := e.svc.Runs.Briefing(ctx, run); !strings.Contains(b.Prompt, "mcp__zunft__search_jira") || strings.Contains(b.Prompt, "## Jira issues it mentions") {
		t.Errorf("connected, nothing mentioned:\n%s", b.Prompt)
	}
	// The change mentions two issues in its description, one Zunft doesn't have.
	if _, err := e.pool.Exec(ctx, "UPDATE review_requests SET description = 'Fixes PAY-101, see PAY-117 and OPS-9.' WHERE id = $1", rr.ID); err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Jira issues it mentions", "PAY-101: billing-api: time out ledger calls after 2 s", "PAY-117: Idempotency for invoice creation", "Comments:"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("briefing lacks %q:\n%s", want, b.Prompt)
		}
	}
	if strings.Contains(b.Prompt, "OPS-9:") {
		t.Error("an issue Zunft doesn't have can't be in the briefing")
	}
}
