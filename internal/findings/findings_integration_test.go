package findings_test

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/testdb"
)

func TestReportLifecycle(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	s := findings.New(pool)
	r := func(fp string) findings.Result {
		return findings.Result{Detector: "no-owner", Fingerprint: fp, Domain: "architecture", Severity: "low", Title: fp, Explanation: "x"}
	}
	dets := []string{"no-owner"}

	if opened, resolved, err := s.Report(t.Context(), dets, nil, []findings.Result{r("a"), r("b"), r("c")}); err != nil || opened != 3 || resolved != 0 {
		t.Fatalf("first pass: %d opened, %d resolved, %v", opened, resolved, err)
	}
	list, _ := s.List(t.Context(), "", 10)
	ids := map[string]string{}
	for _, f := range list {
		ids[f.Title] = f.ID.String()
	}
	b, _ := findIn(list, "b")
	if _, err := s.Decide(t.Context(), lena, b, enum.FindingDismissed, ""); err == nil {
		t.Error("dismissing needs a reason")
	}
	// At most 1000 characters, however many bytes they take.
	if _, err := s.Decide(t.Context(), lena, b, enum.FindingDismissed, strings.Repeat("ü", 1001)); err == nil {
		t.Error("a reason of 1001 characters must be refused")
	}
	if _, err := s.Decide(t.Context(), lena, b, enum.FindingDismissed, strings.Repeat("ü", 1000)); err != nil {
		t.Errorf("a reason of 1000 characters: %v", err)
	}
	if _, err := s.Decide(t.Context(), lena, b, enum.FindingDismissed, "Owned by the platform team, outside our catalog."); err != nil {
		t.Fatal(err)
	}

	// The next pass no longer sees a; b and c are still there.
	if opened, resolved, err := s.Report(t.Context(), dets, nil, []findings.Result{r("b"), r("c")}); err != nil || opened != 0 || resolved != 1 {
		t.Fatalf("second pass: %d opened, %d resolved, %v", opened, resolved, err)
	}
	// a comes back: it opens again. b stays dismissed.
	if _, _, err := s.Report(t.Context(), dets, nil, []findings.Result{r("a"), r("b"), r("c")}); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List(t.Context(), "", 10)
	status := map[string]string{}
	for _, f := range list {
		status[f.Title] = string(f.Status)
	}
	if status["a"] != "new" || status["b"] != "dismissed" || status["c"] != "new" {
		t.Errorf("status = %v", status)
	}
	stats, _ := s.Stats(t.Context())
	if len(stats) != 1 || stats[0].Open != 2 || stats[0].Dismissed != 1 {
		t.Errorf("stats = %+v", stats)
	}
}

// A decision keeps the note it was made with, and the name of who made it: why a finding isn't
// for now, how it was fixed. Neither stays on a finding that later closes or comes back by
// itself, where they would name someone for what a check did.
func TestDecisionNotes(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	lena, _ := core.New(pool, slog.Default()).LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	s := findings.New(pool)
	r := func(fp string) findings.Result {
		return findings.Result{Detector: "no-owner", Fingerprint: fp, Domain: "architecture", Severity: "low", Title: fp, Explanation: "x"}
	}
	dets := []string{"no-owner"}
	if _, _, err := s.Report(ctx, dets, nil, []findings.Result{r("later"), r("fixed")}); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx, "", 10)
	later, _ := findIn(list, "later")
	fixed, _ := findIn(list, "fixed")

	// Not now: it stays open, with why.
	f, err := s.Decide(ctx, lena, later, enum.FindingAcknowledged, "  Planned with the chart upgrade in January. ")
	if err != nil || f.Status != enum.FindingAcknowledged || f.Reason != "Planned with the chart upgrade in January." || f.DecidedBy != "Lena" {
		t.Fatalf("set aside for now: %+v, %v", f, err)
	}
	if _, err := s.Decide(ctx, lena, later, enum.FindingAcknowledged, strings.Repeat("ü", 1001)); err == nil {
		t.Error("a note of 1001 characters must be refused")
	}
	// Resolved by hand: with how, if someone says.
	if f, err = s.Decide(ctx, lena, fixed, enum.FindingResolved, "Fixed by hand in #214."); err != nil || f.Status != enum.FindingResolved || f.Reason != "Fixed by hand in #214." || f.ResolvedAt == nil {
		t.Fatalf("resolved with a note: %+v, %v", f, err)
	}
	if f, err = s.Decide(ctx, lena, fixed, enum.FindingNew, "ignored"); err != nil || f.Status != enum.FindingNew || f.Reason != "" {
		t.Fatalf("reopened: %+v, %v", f, err)
	}
	if f, err = s.Decide(ctx, lena, fixed, enum.FindingResolved, ""); err != nil || f.Status != enum.FindingResolved || f.Reason != "" || f.DecidedBy != "Lena" {
		t.Fatalf("resolved without a note: %+v, %v", f, err)
	}

	// A pass that sees neither: the one set aside closes by itself, and no longer carries Lena's
	// name or note for it.
	if _, resolved, err := s.Report(ctx, dets, nil, nil); err != nil || resolved != 1 {
		t.Fatalf("a pass that sees neither: %d resolved, %v", resolved, err)
	}
	if f, err = s.Get(ctx, later); err != nil || f.Status != enum.FindingResolved || f.Reason != "" || f.DecidedBy != "" {
		t.Errorf("closed by the check: %+v, %v", f, err)
	}
	// The one Lena called fixed is back: new, and not hers any more.
	if _, _, err := s.Report(ctx, dets, nil, []findings.Result{r("fixed")}); err != nil {
		t.Fatal(err)
	}
	if f, err = s.Get(ctx, fixed); err != nil || f.Status != enum.FindingNew || f.Reason != "" || f.DecidedBy != "" || f.ResolvedAt != nil {
		t.Errorf("back again: %+v, %v", f, err)
	}
}

func findIn(list []findings.Finding, title string) (id [16]byte, ok bool) {
	for _, f := range list {
		if f.Title == title {
			return f.ID, true
		}
	}
	return
}

func TestGet(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	s := findings.New(pool)
	r := findings.Result{Detector: "no-owner", Fingerprint: "a", Domain: "architecture", Severity: "medium", Title: "a", Explanation: "x"}
	if _, _, err := s.Report(ctx, []string{"no-owner"}, nil, []findings.Result{r}); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx, "", 10)
	id, _ := findIn(list, "a")
	got, err := s.Get(ctx, id)
	if err != nil || got.Title != "a" || got.Severity != "medium" || got.Status != enum.FindingNew {
		t.Errorf("get: %+v, %v", got, err)
	}
	if _, err := s.Get(ctx, uuid.New()); err != core.ErrNotFound {
		t.Errorf("get unknown: %v", err)
	}
}

func TestOpenPerRepo(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	var repo uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO repos (name, remote) VALUES ('billing', 'https://example.com/billing') RETURNING id`).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	s := findings.New(pool)
	r := func(fp, severity string) findings.Result {
		return findings.Result{Detector: "no-owner", Fingerprint: fp, Domain: "architecture", Severity: severity, Title: fp, Explanation: "x"}
	}
	results := []findings.Result{r("a", "low"), r("b", "medium"), r("c", "high"), r("d", "low")}
	if _, _, err := s.Report(ctx, []string{"no-owner"}, &repo, results); err != nil {
		t.Fatal(err)
	}
	// Catalog-wide findings count for no repository.
	if _, _, err := s.Report(ctx, []string{"no-owner"}, nil, []findings.Result{r("e", "high")}); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx, "", 10)
	d, _ := findIn(list, "d")
	lena, _ := core.New(pool, slog.Default()).LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	if _, err := s.Decide(ctx, lena, d, enum.FindingDismissed, "Not ours to fix."); err != nil {
		t.Fatal(err)
	}
	counts, err := s.OpenPerRepo(ctx)
	if err != nil || len(counts) != 1 || counts[repo] != (findings.OpenCount{Total: 3, Serious: 2, High: 1}) {
		t.Errorf("open per repo: %+v, %v", counts, err)
	}
}
