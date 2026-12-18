package compactor

import (
	"testing"
	"time"

	"zunft/internal/enum"
	"zunft/internal/findings"
)

// The place an engineer rejected is recognised where it moved, and a new line in it is not.
func TestSameCitation(t *testing.T) {
	rejected := findings.Evidence{Repo: "payments/payments-deploy", Path: "billing/values.yaml", Line: 4,
		Snippet: "image: billing-api\nresources:\n  limits:\n    memory: 256Mi", SnippetStart: 1}
	ev := func(repo, path string, line int, snippet string, start int) findings.Evidence {
		return findings.Evidence{Repo: repo, Path: path, Line: line, Snippet: snippet, SnippetStart: start}
	}
	for _, c := range []struct {
		name string
		ev   findings.Evidence
		same bool
	}{
		{"the same line", ev("payments/payments-deploy", "billing/values.yaml", 4, rejected.Snippet, 1), true},
		{"moved down", ev("payments/payments-deploy", "billing/values.yaml", 5, "image: billing-api\nresources:\n  limits:\n    memory: 256Mi", 2), true},
		{"the same line number, new text", ev("payments/payments-deploy", "billing/values.yaml", 4, "image: billing-api\nresources:\n  limits:\n    cpu: 500m", 1), false},
		{"another file", ev("payments/payments-deploy", "billing/probes.yaml", 4, rejected.Snippet, 1), false},
		{"another repository", ev("platform/gateway", "billing/values.yaml", 4, rejected.Snippet, 1), false},
		{"no text, same line", ev("payments/payments-deploy", "billing/values.yaml", 4, "", 0), true},
		{"no text, another line", ev("payments/payments-deploy", "billing/values.yaml", 9, "", 0), false},
	} {
		if got := sameCitation(c.ev, rejected); got != c.same {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A finding decided, judged or closed after a check was planned isn't the check's to judge.
func TestChangedSince(t *testing.T) {
	planned := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	before, after := planned.Add(-time.Hour), planned.Add(time.Minute)
	f := func(status enum.FindingStatus, j *findings.Judgement) findings.Finding {
		return findings.Finding{Status: status, Judgement: j}
	}
	for _, c := range []struct {
		name    string
		f       findings.Finding
		changed bool
	}{
		{"never judged", f(enum.FindingNew, nil), false},
		{"acknowledged", f(enum.FindingAcknowledged, nil), false},
		{"dismissed meanwhile", f(enum.FindingDismissed, nil), true},
		{"resolved meanwhile", f(enum.FindingResolved, nil), true},
		{"noted before", f(enum.FindingNew, &findings.Judgement{Status: "noted", CreatedAt: before}), false},
		{"kept before (Check findings)", f(enum.FindingNew, &findings.Judgement{Status: "kept", CreatedAt: before, DecidedAt: &before}), false},
		{"kept meanwhile", f(enum.FindingNew, &findings.Judgement{Status: "kept", CreatedAt: before, DecidedAt: &after}), true},
		{"judged meanwhile", f(enum.FindingNew, &findings.Judgement{Status: "noted", CreatedAt: after}), true},
		{"waits for an engineer", f(enum.FindingNew, &findings.Judgement{Status: "pending", CreatedAt: before}), true},
	} {
		if got := changedSince(c.f, planned); got != c.changed {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
