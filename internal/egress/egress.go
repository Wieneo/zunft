// Package egress holds the automatic checks for everything that leaves the company: the web
// tools' search queries and addresses now, consult questions later. Every check fails closed:
// a check that can't run refuses the text. Nothing is sent before all checks passed.
package egress

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"sync"
	"unicode"

	"github.com/zricethezav/gitleaks/v8/detect"

	"zunft/internal/codeprint"
)

// MaxQuery is the longest search query: short, so no code or document fits.
const MaxQuery = 120

// MinQuestion and MaxQuestion bound a consult's question: a few paragraphs written for the
// outside, not a document.
const (
	MinQuestion = 20
	MaxQuestion = 4000
)

// CheckOutcome is one check's outcome.
type CheckOutcome struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Result is the outcome of all checks for one text.
type Result struct {
	OK     bool           `json:"ok"`
	Checks []CheckOutcome `json:"checks"`
}

// Reason says why the text was refused, for the agent: the failed checks.
func (r Result) Reason() string {
	var failed []string
	for _, c := range r.Checks {
		if !c.OK {
			failed = append(failed, c.Name+": "+c.Detail)
		}
	}
	return strings.Join(failed, " ")
}

// Finding is personal data found in a text.
type Finding struct {
	Type string // e.g. PERSON, EMAIL_ADDRESS
	Text string
}

// PII finds personal data (Presidio).
type PII interface {
	Find(ctx context.Context, text string) ([]Finding, error)
}

// Names lists the internal names nothing may contain.
type Names interface {
	Terms(ctx context.Context) ([]Term, error)
}

// Code finds passages of our repositories in a text (codeprint).
type Code interface {
	Overlap(ctx context.Context, text string) (codeprint.Match, bool, error)
}

// Judge asks the internal model whether a text could be published under our company's name.
// ours are the internal names made of ordinary words that the text uses as plain words: the
// judge decides whether it means ours (D79).
type Judge func(ctx context.Context, text string, ours []Term) (ok bool, reason string, err error)

// Checker runs the checks. A nil PII, Names, Code or Judge makes its check fail.
type Checker struct {
	PII   PII
	Names Names
	Code  Code
	Judge Judge

	once     sync.Once
	detector *detect.Detector
	initErr  error
}

// Query checks a search query.
func (c *Checker) Query(ctx context.Context, q string) Result {
	switch {
	case strings.TrimSpace(q) == "":
		return result(CheckOutcome{Name: "Short, one line", Detail: "The query is empty."})
	case strings.ContainsAny(q, "\r\n"):
		return result(CheckOutcome{Name: "Short, one line", Detail: "The query must be one line."})
	case len([]rune(q)) > MaxQuery:
		return result(CheckOutcome{Name: "Short, one line", Detail: fmt.Sprintf("The query has %d characters; at most %d are allowed. Use a few search terms.", len([]rune(q)), MaxQuery)})
	}
	return result(append([]CheckOutcome{{Name: "Short, one line", OK: true}}, c.content(ctx, q)...)...)
}

// Question checks a consult's question for an external model.
func (c *Checker) Question(ctx context.Context, q string) Result {
	n := len([]rune(strings.TrimSpace(q)))
	if n < MinQuestion || n > MaxQuestion {
		return result(CheckOutcome{Name: "A question, not a document", Detail: fmt.Sprintf("The question has %d characters; it needs %d to %d.", n, MinQuestion, MaxQuestion)})
	}
	if w := encodedWord(q); w != "" {
		return result(CheckOutcome{Name: "No encoded data", Detail: fmt.Sprintf("%q looks like encoded data.", cutPassage(w))})
	}
	return result(append([]CheckOutcome{{Name: "A question, not a document", OK: true}, {Name: "No encoded data", OK: true}}, c.content(ctx, q)...)...)
}

// encodedWord returns a word of a text that looks like encoded data.
func encodedWord(text string) string {
	for _, w := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(`"'()[]{}<>,;:`+"`", r)
	}) {
		if looksEncoded(strings.Trim(w, ".!?")) {
			return w
		}
	}
	return ""
}

// Address checks an address the agent built itself, e.g. on a documentation host: its path and
// query go out too.
func (c *Checker) Address(ctx context.Context, u *url.URL) Result {
	if seg := encodedData(u); seg != "" {
		return result(CheckOutcome{Name: "No encoded data", Detail: fmt.Sprintf("The address contains %q, which looks like encoded data.", seg)})
	}
	text := u.Host + " " + u.Path
	if q, err := url.QueryUnescape(u.RawQuery); err == nil {
		text += " " + q
	}
	return result(append([]CheckOutcome{{Name: "No encoded data", OK: true}}, c.content(ctx, text)...)...)
}

func result(checks ...CheckOutcome) Result {
	r := Result{OK: true, Checks: checks}
	for _, c := range checks {
		if !c.OK {
			r.OK = false
		}
	}
	return r
}

// content runs the checks on what a text says. The judge, a model call, runs only when the
// others passed.
func (c *Checker) content(ctx context.Context, text string) []CheckOutcome {
	plain := plainText(text)
	if !plain.OK {
		return []CheckOutcome{plain}
	}
	names, ours := c.internalNames(ctx, text)
	checks := []CheckOutcome{plain, c.secrets(text), names, c.code(ctx, text), c.personalData(ctx, text)}
	for _, ch := range checks {
		if !ch.OK {
			return checks
		}
	}
	return append(checks, c.publishable(ctx, text, ours))
}

func (c *Checker) secrets(text string) CheckOutcome {
	ch := CheckOutcome{Name: "No secrets"}
	c.once.Do(func() { c.detector, c.initErr = detect.NewDetectorDefaultConfig() })
	if c.initErr != nil {
		ch.Detail = "The secret scanner isn't available."
		return ch
	}
	if found := c.detector.DetectString(text); len(found) > 0 {
		ch.Detail = "gitleaks found " + found[0].RuleID + "."
		return ch
	}
	ch.OK = true
	return ch
}

// internalNames refuses distinctive names, and ordinary-word names as code writes them; it
// returns the ordinary-word names the text uses as plain words, for the judge (D79).
func (c *Checker) internalNames(ctx context.Context, text string) (CheckOutcome, []Term) {
	ch := CheckOutcome{Name: "No internal names"}
	if c.Names == nil {
		ch.Detail = "The list of internal names isn't available."
		return ch, nil
	}
	terms, err := c.Names.Terms(ctx)
	if err != nil {
		ch.Detail = "The list of internal names isn't available."
		return ch, nil
	}
	t, found, ours := scan(terms, text)
	if found {
		ch.Detail = fmt.Sprintf("%q is an internal name (%s).", t.Text, t.Source)
		if t.Ordinary {
			ch.Detail = fmt.Sprintf("%q is an internal name (%s), written as code writes it. As plain words the judge decides.", t.Text, t.Source)
		}
		return ch, nil
	}
	ch.OK = true
	if len(ours) > 0 {
		var names []string
		for _, o := range ours {
			names = append(names, fmt.Sprintf("%q", o.Text))
		}
		ch.Detail = "Ordinary words that are also our names, left to the judge: " + strings.Join(names, ", ") + "."
	}
	return ch, ours
}

func (c *Checker) code(ctx context.Context, text string) CheckOutcome {
	ch := CheckOutcome{Name: "No internal code"}
	if c.Code == nil {
		ch.Detail = "The code check isn't available."
		return ch
	}
	m, found, err := c.Code.Overlap(ctx, text)
	switch {
	case err != nil:
		ch.Detail = "The code check isn't available."
	case found:
		ch.Detail = fmt.Sprintf("The text repeats a passage of the repository %s: %q. Describe it in your own words.", m.Repo, cutPassage(m.Passage))
	default:
		ch.OK = true
	}
	return ch
}

func cutPassage(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

func (c *Checker) personalData(ctx context.Context, text string) CheckOutcome {
	ch := CheckOutcome{Name: "No personal data"}
	if c.PII == nil {
		ch.Detail = "The personal-data check isn't configured (ZUNFT_PRESIDIO_URL)."
		return ch
	}
	found, err := c.PII.Find(ctx, text)
	if err != nil {
		ch.Detail = "The personal-data check isn't available."
		return ch
	}
	if len(found) > 0 {
		var parts []string
		for _, f := range found {
			parts = append(parts, fmt.Sprintf("%s %q", f.Type, f.Text))
		}
		ch.Detail = "Presidio found " + strings.Join(parts, ", ") + "."
		return ch
	}
	ch.OK = true
	return ch
}

func (c *Checker) publishable(ctx context.Context, text string, ours []Term) CheckOutcome {
	ch := CheckOutcome{Name: "Publishable"}
	if c.Judge == nil {
		ch.Detail = "The judge isn't available."
		return ch
	}
	ok, reason, err := c.Judge(ctx, text, ours)
	switch {
	case err != nil:
		ch.Detail = "The judge couldn't decide: " + err.Error()
	case !ok:
		ch.Detail = reason
	default:
		ch.OK = true
		ch.Detail = reason
	}
	return ch
}

// encodedData returns a path segment or query word that looks like encoded data: base64 and
// the like mix upper case, lower case and digits, which slugs, words and versions don't; long
// hex beyond a commit hash; or anything long and random.
func encodedData(u *url.URL) string {
	parts := strings.Split(u.Path, "/")
	for _, vs := range u.Query() {
		for _, v := range vs {
			parts = append(parts, strings.Fields(v)...)
		}
	}
	for _, p := range parts {
		if looksEncoded(p) {
			return p
		}
	}
	return ""
}

// looksEncoded: base64 and the like mix upper case, lower case and digits, which slugs, words
// and versions don't; long hex beyond a commit hash; or anything long and random.
func looksEncoded(p string) bool {
	var upper, lower, digit bool
	hexRun, maxHex := 0, 0
	for _, r := range p {
		upper = upper || unicode.IsUpper(r)
		lower = lower || unicode.IsLower(r)
		digit = digit || unicode.IsDigit(r)
		if strings.ContainsRune("0123456789abcdefABCDEF", r) {
			hexRun++
			maxHex = max(maxHex, hexRun)
		} else {
			hexRun = 0
		}
	}
	return (len(p) >= 16 && upper && lower && digit) || maxHex > 40 || (len(p) >= 24 && entropy(p) > 4.3)
}

// entropy is the Shannon entropy of s in bits per character.
func entropy(s string) float64 {
	counts := map[rune]int{}
	n := 0
	for _, r := range s {
		counts[r]++
		n++
	}
	var h float64
	for _, c := range counts {
		p := float64(c) / float64(n)
		h -= p * math.Log2(p)
	}
	return h
}

// normalize lowercases a text and turns everything but letters and digits into single
// spaces, so "billing-api", "billing_api" and "Billing API" all read "billing api".
func normalize(s string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(fold(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}
