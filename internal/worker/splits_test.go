package worker

import (
	"reflect"
	"testing"

	"zunft/internal/organizer"
)

// A change that fits one run becomes a case of one part when the OpenCodeReview pass runs:
// QA still reviews the whole change, and the synthesis merges both reviews (D131).
func TestWholePlan(t *testing.T) {
	plan := organizer.Plan{
		Files: []organizer.ChangedFile{
			{Path: "api/a.go", Added: 20}, {Path: "core/c.go", Added: 10}, {Path: "go.sum", Added: 300},
		},
		Skipped: []string{"go.sum"},
		Tokens:  300,
	}
	got := wholePlan(plan)
	want := []organizer.PlanPart{{Title: "the change", Files: []string{"api/a.go", "core/c.go"}, Tokens: 300}}
	if len(got.Parts) != 1 || !reflect.DeepEqual(got.Parts[0].Files, want[0].Files) || got.Parts[0].Title != want[0].Title || got.Parts[0].Tokens != want[0].Tokens {
		t.Fatalf("wholePlan: %+v, want %+v", got.Parts, want)
	}
}
