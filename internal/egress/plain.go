package egress

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// plainText refuses text that hides what it says from the other checks and from the engineer who
// approves it: invisible characters (a zero-width space splits a name so it no longer matches),
// words that mix scripts (a Cyrillic "а" in a Latin name), and text that talks to the judge.
func plainText(text string) CheckOutcome {
	ch := CheckOutcome{Name: "Plain text"}
	for _, r := range text {
		if r == '\n' || r == '\t' || r == '\r' {
			continue
		}
		if unicode.In(r, unicode.Cf, unicode.Co, unicode.Cs, unicode.Cc) || unicode.In(r, unicode.Variation_Selector) {
			ch.Detail = fmt.Sprintf("The text contains an invisible character (U+%04X). Write it in plain text.", r)
			return ch
		}
	}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) }) {
		if scripts := scriptsOf(w); len(scripts) > 1 {
			ch.Detail = fmt.Sprintf("The word %q mixes %s letters. Write it in one script.", w, strings.Join(scripts, " and "))
			return ch
		}
	}
	if strings.Contains(strings.ToLower(text), "publishable") {
		ch.Detail = "The text mentions the judge's verdict (publishable). Leave that out."
		return ch
	}
	ch.OK = true
	return ch
}

// scripts are the alphabets whose letters look alike.
var scripts = []struct {
	name  string
	table *unicode.RangeTable
}{
	{"Latin", unicode.Latin}, {"Cyrillic", unicode.Cyrillic}, {"Greek", unicode.Greek},
	{"Armenian", unicode.Armenian}, {"Cherokee", unicode.Cherokee},
}

func scriptsOf(word string) []string {
	var out []string
	for _, r := range word {
		if !unicode.IsLetter(r) {
			continue
		}
		name := "other"
		for _, s := range scripts {
			if unicode.Is(s.table, r) {
				name = s.name
				break
			}
		}
		if name != "other" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// fold brings a text into one form before matching: NFKC turns full-width and other
// compatibility forms into plain letters ("ｂｉｌｌｉｎｇ" reads "billing"), and invisible
// characters go.
func fold(s string) string {
	s = norm.NFKC.String(s)
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cf) || unicode.In(r, unicode.Variation_Selector) {
			return -1
		}
		return r
	}, s)
}
