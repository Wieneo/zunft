// Package gfm is how Zunft's comments and reviews on GitHub look (D147): a headline with one
// emoji that says where things stand, a few plain lines, long or secondary text folded, and
// small print at the end. Where Zunft's work has steps, a line shows which one it is at, and a
// bar how far a review in parts is; both move as Zunft edits the comment. Only what GitHub
// renders in a comment and what still reads in the mail GitHub sends: no images, which a Zunft
// inside a company's network can't serve to GitHub.
package gfm

import "strings"

// Title is a comment's headline: one emoji, and where things stand in a few words.
func Title(emoji, text string) string { return "### " + emoji + " " + text + "\n\n" }

// Fold hides text behind a line to click: an agent's summary, an earlier review. Empty for no
// text.
func Fold(summary, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	return "\n\n<details>\n<summary>" + summary + "</summary>\n\n" + text + "\n\n</details>"
}

// Important is a box for what waits for a person.
func Important(text string) string {
	return "\n\n> [!IMPORTANT]\n> " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n> ")
}

// Small is small print under a comment.
func Small(text string) string { return "\n\n<sub>" + text + "</sub>" }

// Quote is text as a quote.
func Quote(text string) string {
	return "> " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n> ")
}

// Steps is a line of steps: those before now are done, the one at now is under way and carries
// the note, the rest are to come. With now past the last step, all are done.
func Steps(now int, note string, names ...string) string {
	out := make([]string, len(names))
	for i, n := range names {
		switch {
		case i < now:
			out[i] = "✅ " + n
		case i == now:
			out[i] = "**⏳ " + n + note + "**"
		default:
			out[i] = n
		}
	}
	return "\n\n" + strings.Join(out, " → ")
}

// Bar is how far something is, as a bar of ten: ▰▰▰▱▱▱▱▱▱▱ for 3 of 10.
func Bar(done, of int) string {
	if of <= 0 {
		return ""
	}
	n := min(max(done, 0), of) * 10 / of
	return strings.Repeat("▰", n) + strings.Repeat("▱", 10-n)
}
