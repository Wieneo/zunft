package indexer

import (
	"regexp"
	"strings"
)

// The shortest quote that stands for a reference, after comparing as below.
const minQuote = 6

// lineNumber is a line number a model put in front of a quote it copied from a numbered view.
var lineNumber = regexp.MustCompile(`^\s*\d+\s*(?:[:|→]|\t)\s*`)

// comparable is text as quotes are compared: case ignored, quote marks left out, whitespace
// collapsed, as small models copy text loosely.
func comparable(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer(`"`, "", "'", "", "`", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// locate finds the Indexer's quote in a file (D93): the line nearest to the one it cited where the
// quote is, counted from 1, or 0 when the file doesn't contain it. A quote over several lines is
// looked for by its longest line; a line number in front of it is left out.
func locate(lines []string, near int, quote string) int {
	q := ""
	for part := range strings.SplitSeq(quote, "\n") {
		if p := comparable(lineNumber.ReplaceAllString(part, "")); len(p) > len(q) {
			q = p
		}
	}
	if len(q) < minQuote {
		return 0
	}
	best := 0
	for i, l := range lines {
		if !strings.Contains(comparable(l), q) {
			continue
		}
		if n := i + 1; best == 0 || distance(n, near) < distance(best, near) {
			best = n
		}
	}
	return best
}

func distance(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}
