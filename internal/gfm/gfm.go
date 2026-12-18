// Package gfm is how Zunft's comments and reviews on GitHub look (D147): a headline with one
// emoji that says where things stand, a few plain lines, long or secondary text folded, and
// small print at the end. Where Zunft's work has steps, a line shows which one it is at, and a
// bar how far a review in parts is; both move as Zunft edits the comment. Only what GitHub
// renders in a comment and what still reads in the mail GitHub sends. The one picture is Zunft's
// mark at work (AtWork, D149), which comes from Zunft's public pages and never from the Zunft
// that writes, since one inside a company's network can't serve GitHub anything.
package gfm

import "strings"

// Mark is where Zunft's mark at work is published: docs/public/github/working.svg, on the docs
// site. Comments already on GitHub point at it, so the file keeps this address.
const Mark = "https://zunft-org.github.io/zunft/github/working.svg"

// AtWork is the sign in the headline of a text that says Zunft is doing something right now.
// With moving it is Zunft's mark with a wave running along it, and the emoji where the picture
// isn't shown; else the emoji.
//
// GitHub mails a comment as it is first posted, and a picture in a mail would move for good,
// where the mail program shows it at all. So moving is for text that arrives by an edit, which
// GitHub mails to nobody. And it is for github.com, which fetches the picture itself and serves
// it from its own proxy: on a GitHub Enterprise server that can't reach outside it would be a
// broken picture, and without a proxy each reader's browser would ask Zunft's public pages.
func AtWork(emoji string, moving bool) string {
	if !moving {
		return emoji
	}
	return `<img src="` + Mark + `" width="24" height="24" alt="` + emoji + `">`
}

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
