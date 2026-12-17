package outbox

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"

	"zunft/internal/engineer"
)

// bodyFragment is one piece of the pull request body Zunft writes for a change, and the words
// of a heading that ask for it.
type bodyFragment struct {
	key   string   // task, related, did, tests: the order they go in the body
	body  string   // the fragment verbatim; "" when there is none
	words []string // substrings of a heading, lowercased, that claim the fragment
}

// bodyFragments are the pieces of the body for a change: the task's description, the
// repositories the case also changes (D112), what the Engineer did, and how the tests ran. The
// task's description and the Engineer's summary get at most describe and summary bytes; with 0,
// they're left out.
func bodyFragments(wi engineer.WorkItem, cs engineer.ChangeSet, others []string, describe, summary int) []bodyFragment {
	var task string
	if d := strings.TrimSpace(wi.Description); d != "" && describe > 0 {
		task = clip(d, describe)
	}
	var related string
	if len(others) > 0 {
		related = fmt.Sprintf("This change belongs to a piece of work that also changes %s: Zunft planned them together, "+
			"each as a task of its own, and they belong merged together.", strings.Join(others, ", "))
	}
	var did string
	if cs.Summary != "" && summary > 0 {
		did = clip(cs.Summary, summary)
	}
	var tests string
	if cs.TestCommand != "" && cs.TestExit != nil {
		tests = fmt.Sprintf("Tests: `%s` exited with %d in Zunft's sandbox.", cs.TestCommand, *cs.TestExit)
	}
	return []bodyFragment{
		{key: "task", body: task, words: []string{"task", "summary", "overview", "description", "what", "issue", "problem", "background", "context", "goal", "change"}},
		{key: "related", body: related, words: []string{"related", "repositor", "depend", "impact", "scope", "affect"}},
		{key: "did", body: did, words: []string{"engineer", "did", "done", "implement", "approach", "work", "what", "change", "fix"}},
		{key: "tests", body: tests, words: []string{"test", "check", "verif", "quality", "ci", "validat", "spec"}},
	}
}

// testsCovered says whether the change's own evidence covers a claim about its tests.
func testsCovered(cs engineer.ChangeSet) bool { return cs.TestCommand != "" && cs.TestExit != nil }

// arrangeBody fills the repository's pull request template with Zunft's account of the change
// and returns the pull request body. Each of the template's headings stays exactly as it is,
// and each of Zunft's fragments is put under the first heading whose words claim it. A checkbox
// is checked only where the change's evidence covers its claim. Fragments no heading asked for
// are appended below the template, and attribution (the task's link, who approved the push) is
// always the last line.
func arrangeBody(template string, frags []bodyFragment, attribution string, cs engineer.ChangeSet) string {
	secs := splitTemplate(template)
	// Where each fragment goes: under the first heading whose words claim it; -1: none does.
	at := make([]int, len(frags))
	for j, f := range frags {
		at[j] = -1
		if f.body == "" {
			continue
		}
		for i, s := range secs {
			if s.heading != "" && claimedBy(s.heading, f.words) {
				at[j] = i
				break
			}
		}
	}
	var out []string
	for i, s := range secs {
		if s.heading != "" {
			out = append(out, s.heading)
		}
		placed := false
		for j, f := range frags {
			if at[j] == i {
				if !placed {
					out = append(out, "") // a blank line between the heading and its fill-in
					placed = true
				}
				out = append(out, f.body)
			}
		}
		if placed {
			out = append(out, "")
		}
		content := s.content
		if placed && len(content) > 0 && content[0] == "" {
			content = content[1:] // the fill-in's blank line already separates
		}
		out = append(out, checkboxes(content, cs)...)
	}
	appended := false
	for j, f := range frags {
		if at[j] == -1 && f.body != "" {
			if !appended {
				// The appended fragments start on their own, after the template (whose last
				// content line may already be the blank one).
				if len(out) == 0 || out[len(out)-1] != "" {
					out = append(out, "")
				}
				appended = true
			}
			out = append(out, f.body, "")
		}
	}
	out = append(out, attribution)
	return strings.Join(out, "\n") + "\n"
}

// templateHeadings are the template's headings, verbatim, one per line: the shape of a template
// for a form an address must hold when the template itself doesn't fit.
func templateHeadings(tpl string) string {
	var heads []string
	for _, line := range strings.Split(tpl, "\n") {
		if headingLine.MatchString(line) {
			heads = append(heads, line)
		}
	}
	return strings.Join(heads, "\n")
}

// section is one pull request template section: a heading and the lines that follow it, or, for
// the first, the text before the first heading; empty lines stay as lines of the section.
type section struct {
	heading string
	content []string
}

func splitTemplate(tpl string) []section {
	var secs []section
	var content []string
	secs = append(secs, section{}) // the text before the first heading
	for _, line := range strings.Split(tpl, "\n") {
		if headingLine.MatchString(line) {
			secs[len(secs)-1].content = append(secs[len(secs)-1].content, content...)
			content = nil
			secs = append(secs, section{heading: line})
		} else {
			content = append(content, line)
		}
	}
	secs[len(secs)-1].content = append(secs[len(secs)-1].content, content...)
	return secs
}

var headingLine = regexp.MustCompile(`^#{1,6} `)

// claimedBy says whether a heading's words ask for a fragment the listed words describe: the
// heading is lowercased and each of the fragment's words sought in it.
func claimedBy(heading string, words []string) bool {
	h := strings.ToLower(heading)
	for _, w := range words {
		if strings.Contains(h, w) {
			return true
		}
	}
	return false
}

// checkboxes returns a section's lines, with each checkbox marked where the change's evidence
// covers its claim. A line that names its tests is checked when the tests ran in Zunft's
// sandbox; anything else — documentation, chores — stays as the template has it, for the change
// gives no evidence for it.
func checkboxes(content []string, cs engineer.ChangeSet) []string {
	out := make([]string, 0, len(content))
	for _, line := range content {
		if m := checkbox.FindStringSubmatch(line); m != nil && testsCovered(cs) && claimedBy(m[2], []string{"test", "check", "verif", "spec", "quality", "ci"}) {
			out = append(out, m[1]+" [x] "+m[2])
			continue
		}
		out = append(out, line)
	}
	return out
}

var checkbox = regexp.MustCompile(`^(\s*[-*])\s+\[\s\]\s*(.*)$`)

// attribution is the last line of the body: the task, linked in Zunft, and who approved the
// push.
func attribution(wi engineer.WorkItem, by, baseURL string) string {
	task := strings.NewReplacer("[", "(", "]", ")").Replace(wi.Title)
	if baseURL != "" {
		task = fmt.Sprintf("[%s](%s/work/tasks/%s)", task, baseURL, wi.ID)
	}
	return fmt.Sprintf("---\nMade by Zunft's Engineer for the task %s. %s approved pushing it in Zunft. "+
		"Each approved change of the task replaces this branch.", task, cmp.Or(by, "An engineer"))
}
