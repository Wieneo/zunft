package outbox

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"zunft/internal/engineer"
)

// The arrangement of the body: each heading of the repository's template stays, Zunft's pieces
// go under the first heading whose words claim them, a checkbox is checked only where the
// change's evidence covers it, and the attribution line ends the body.
func TestPullBodyArrangesTemplate(t *testing.T) {
	exit := 0
	wi := engineer.WorkItem{ID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), Title: "Add Median", Description: "Median of a slice, for the report."}
	cs := engineer.ChangeSet{Summary: "Added median.go", TestCommand: "go test ./...", TestExit: &exit}
	template := "## Summary\n\nWhat does this change do?\n\n## What the Engineer did\n\n## Tests\n\n- [ ] Tests run in Zunft's sandbox\n- [ ] Documentation updated\n"
	body := arrangeBody(template, bodyFragments(wi, cs, nil, 6000, 4000), attribution(wi, "Lena Hoffmann", "https://zunft.example.com"), cs)

	for _, want := range []string{
		"## Summary\n\nMedian of a slice, for the report.\n\nWhat does this change do?",
		"## What the Engineer did\n\nAdded median.go",
		"## Tests\n\nTests: `go test ./...` exited with 0 in Zunft's sandbox.",
		"- [x] Tests run in Zunft's sandbox",
		"- [ ] Documentation updated",
		"Lena Hoffmann approved pushing it in Zunft. Each approved change of the task replaces this branch.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the body lacks %q:\n%s", want, body)
		}
	}
	// The task's link is in the attribution, and the attribution is the last line.
	link := "[Add Median](https://zunft.example.com/work/tasks/" + wi.ID.String() + ")"
	if !strings.Contains(body, link) || !strings.HasSuffix(body, "Each approved change of the task replaces this branch.\n") {
		t.Errorf("the attribution: %s", body)
	}
	// No fragment goes anywhere it isn't asked for.
	for _, want := range []string{"- [ ] Tests run in Zunft's sandbox", "## What Zunft's Engineer did"} {
		if strings.Contains(body, want) {
			t.Errorf("the body must not contain %q:\n%s", want, body)
		}
	}
}

// A fragment whose heading the template never has is appended above the attribution; the
// template's own text stays as it is.
func TestPullBodyAppendsUnclaimedFragments(t *testing.T) {
	exit := 0
	wi := engineer.WorkItem{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Title: "Add Median", Description: "Median of a slice."}
	cs := engineer.ChangeSet{Summary: "Added median.go", TestCommand: "go test ./...", TestExit: &exit}
	template := "## Overview\n\nThe template's own words.\n"
	body := arrangeBody(template, bodyFragments(wi, cs, nil, 6000, 4000), attribution(wi, "Lena Hoffmann", ""), cs)
	// "Overview" asks for the task; the Engineer's work and the tests no heading asks for are
	// appended after the template, and the attribution ends the body.
	if !strings.Contains(body, "## Overview\n\nMedian of a slice.\n\nThe template's own words.\n\nAdded median.go\n\nTests: `go test ./...` exited with 0 in Zunft's sandbox.\n\n") {
		t.Errorf("the body:\n%s", body)
	}
	if strings.Contains(body, "## What Zunft's Engineer did") {
		t.Errorf("the no-template label must not appear in a template's body:\n%s", body)
	}
}

// Without a template the body is exactly Zunft's own, byte for byte.
func TestPullBodyNoTemplate(t *testing.T) {
	exit := 0
	wi := engineer.WorkItem{ID: uuid.MustParse("33333333-3333-3333-3333-333333333333"), Title: "Add Median", Description: "Median of a slice, for the report."}
	cs := engineer.ChangeSet{Summary: "Added median.go", TestCommand: "go test ./...", TestExit: &exit}
	s := &Service{baseURL: "https://zunft.example.com"}
	got := s.pullBody(wi, cs, "Lena Hoffmann", "", []string{"api"}, 6000, 4000)
	want := "Median of a slice, for the report.\n\n" +
		"This change belongs to a piece of work that also changes api: Zunft planned them together, each as a task of its own, and they belong merged together.\n\n" +
		"### What Zunft's Engineer did\n\nAdded median.go\n\n" +
		"Tests: `go test ./...` exited with 0 in Zunft's sandbox.\n\n" +
		"---\nMade by Zunft's Engineer for the task [Add Median](https://zunft.example.com/work/tasks/" + wi.ID.String() + "). " +
		"Lena Hoffmann approved pushing it in Zunft. Each approved change of the task replaces this branch."
	if got != want {
		t.Errorf("no-template body:\n got %q\nwant %q", got, want)
	}
	// The rooms still cut the task and the summary out entirely at zero.
	if minimal := s.pullBody(wi, cs, "Lena Hoffmann", "", nil, 0, 0); strings.Contains(minimal, "Median of a slice") || strings.Contains(minimal, "Added median.go") {
		t.Errorf("a zero room must drop the task and the summary: %q", minimal)
	}
}

// The Engineer drafted the change's pull request from the repository's template (D124): that
// draft is the body as it is, cut to what a path holds, and the attribution still ends it. The
// title is the draft's; without one, the task's.
func TestPullBodyUsesTheEngineersDraft(t *testing.T) {
	wi := engineer.WorkItem{ID: uuid.MustParse("44444444-4444-4444-4444-444444444444"), Title: "Add Median", Description: "Median of a slice, for the report."}
	draft := "## Summary\n\nMedian of a slice, with tests."
	cs := engineer.ChangeSet{PRTitle: "stats: add Median", PRBody: draft}
	s := &Service{baseURL: "https://zunft.example.com"}
	want := draft + "\n\n" + attribution(wi, "Lena Hoffmann", "https://zunft.example.com")
	if got := s.pullBody(wi, cs, "Lena Hoffmann", "", nil, 6000, 4000); got != want {
		t.Errorf("the draft's body:\n got %q\nwant %q", got, want)
	}
	if got := prTitle(wi, cs); got != "stats: add Median" {
		t.Errorf("prTitle = %q, want the draft's", got)
	}
	if got := prTitle(wi, engineer.ChangeSet{}); got != wi.Title {
		t.Errorf("prTitle without a draft = %q, want the task's title", got)
	}
	// A room the draft doesn't fit is cut; a zero room drops the draft like the task and summary.
	room := s.pullBody(wi, cs, "Lena Hoffmann", "", nil, 0, 20)
	if strings.Contains(room, "with tests.") || strings.HasPrefix(room, draft) {
		t.Errorf("a room must cut the draft: %q", room)
	}
	if minimal := s.pullBody(wi, cs, "Lena Hoffmann", "", nil, 0, 0); minimal != attribution(wi, "Lena Hoffmann", "https://zunft.example.com") {
		t.Errorf("a zero room must leave only the attribution: %q", minimal)
	}
}
