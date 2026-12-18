package pulls

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"zunft/internal/db/dbq"
	"zunft/internal/gfm"
	"zunft/internal/outbox"
	"zunft/internal/runs"
)

// noticeKind is which of a pull request's two notices a comment belongs to: the one about its
// failing checks, or the one about a merge conflict (D97, D133). Each pull request keeps one
// comment of each, edited in place, so a new failure or a new conflict never adds one. What
// becomes of Zunft's fix or rebase is said there too (D140, D141): that it waits for an ack and
// why, that it was pushed, with or without an ack, or why it wasn't; a fix in the one about
// checks, a rebase in the one about conflicts.
type noticeKind int

const (
	noticeChecks noticeKind = iota
	noticeConflicts
)

// notice posts or updates a pull request's comment of a kind, with the GitHub App, where it
// covers the repository. The pull request's row carries the comment's id: the first notice posts
// the comment and keeps the id, later ones edit it. Only Zunft's own pull requests reach it. A
// refusal is only logged — the task shows the same, and the next look tries again. After its
// first lines, every notice says whether a push of its kind waits for an ack (waiting), and
// ends with the pushes of its kind that Zunft made without an ack (ownPushes).
func (s *Service) notice(ctx context.Context, pr dbq.PullRequest, kind noticeKind, body string) {
	if s.app == nil {
		return
	}
	// As the row is now: the comment's id may have been kept, and a push counted, since the
	// caller read it.
	if now, err := s.q.GetPullRequest(ctx, pr.ID); err == nil {
		pr = now
	}
	body += s.waiting(ctx, pr, kind) + s.ownPushes(ctx, pr, kind) + gfm.Small("Zunft keeps this comment current as its work goes on.")
	id := pr.CheckNoticeCommentID
	if kind == noticeConflicts {
		id = pr.ConflictNoticeCommentID
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		s.log.Warn("github: a notice on a pull request", "pull", pr.Number, "err", err)
		return
	}
	r, ok := s.app.Covers(repo.Remote)
	if !ok {
		return
	}
	if id != 0 {
		if err := s.app.EditComment(ctx, r, id, body); err != nil {
			s.log.Warn("github: update a notice on a pull request", "pull", pr.Number, "err", err)
		}
		return
	}
	nid, err := s.app.Comment(ctx, r, int(pr.Number), body)
	if err != nil {
		s.log.Warn("github: a notice on a pull request", "pull", pr.Number, "err", err)
		return
	}
	if kind == noticeChecks {
		err = s.q.SetCheckNoticeComment(ctx, dbq.SetCheckNoticeCommentParams{ID: pr.ID, CommentID: nid})
	} else {
		err = s.q.SetConflictNoticeComment(ctx, dbq.SetConflictNoticeCommentParams{ID: pr.ID, CommentID: nid})
	}
	if err != nil {
		s.log.Warn("github: keep a notice's comment", "pull", pr.Number, "err", err)
	}
}

// howManyFailures a notice names on the pull request: the first few, so a crowded check suite
// doesn't fill the comment.
const howManyFailures = 5

// checksNotice is what a pull request's checks comment says when the Engineer starts a fix
// (D97): what failed, and that a new commit is on its way.
func checksNotice(pr dbq.PullRequest, failures []runs.CheckFailure, sign string) string {
	var b strings.Builder
	b.WriteString(gfm.Title(sign, "Zunft is fixing the failing checks"))
	fmt.Fprintf(&b, "Checks failed on `%s` at `%s`. Zunft's Engineer is fixing them; a new commit will be pushed here.",
		pr.HeadBranch, cut(pr.HeadSha, 8))
	if len(failures) > 0 {
		b.WriteString("\n\nFailed:")
		n := min(len(failures), howManyFailures)
		for _, f := range failures[:n] {
			fmt.Fprintf(&b, "\n- `%s` (%s)", f.Name, f.Conclusion)
		}
		if len(failures) > n {
			fmt.Fprintf(&b, "\n- and %d more", len(failures)-n)
		}
	}
	return b.String() + fixSteps(0, "")
}

// moving says whether a text that says Zunft is at work shows its moving mark (gfm.AtWork,
// D149): only one that arrives by an edit, which GitHub mails to nobody, and only on github.com.
func (s *Service) moving(edit bool) bool { return edit && s.app != nil && s.app.Public() }

// fixSteps is the line that shows how far a fix for failing checks is: made, pushed, and
// through CI. It moves as Zunft edits the notice (D147).
func fixSteps(now int, note string) string { return gfm.Steps(now, note, "Fix", "Push", "CI") }

// rebaseSteps is the same for a rebase: made, and pushed.
func rebaseSteps(now int, note string) string { return gfm.Steps(now, note, "Rebase", "Push") }

// checksGreen is what the checks comment is edited to when the failure is gone (D127).
func checksGreen(pr dbq.PullRequest, sha string) string {
	return gfm.Title("✅", "Checks pass") + fmt.Sprintf("Checks pass on `%s` at `%s`.", pr.HeadBranch, cut(sha, 8))
}

// conflictNotice is what a pull request's conflicts comment says when its rebase starts (D133):
// the default branch moved and the merge stands on the files, and the Engineer is on it.
func conflictNotice(files []byte, sign string) string {
	var names []string
	_ = json.Unmarshal(files, &names)
	var b strings.Builder
	b.WriteString(gfm.Title(sign, "Zunft is rebasing this branch"))
	b.WriteString("The default branch moved, and this branch can no longer be merged into it")
	switch len(names) {
	case 0:
		b.WriteString(".")
	case 1:
		fmt.Fprintf(&b, ": the merge stands on `%s`.", names[0])
	default:
		b.WriteString(": the merge stands on ")
		for i, n := range names {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "`%s`", n)
		}
		b.WriteString(".")
	}
	b.WriteString("\n\nZunft's Engineer is rebasing the branch onto the current default branch; a new version will be pushed here for review once the rebase is done.")
	return b.String() + rebaseSteps(0, "")
}

// conflictCleared is what the conflicts comment is edited to when the branch merges again.
func conflictCleared(pr dbq.PullRequest) string {
	return gfm.Title("✅", "Mergeable again") + fmt.Sprintf("The branch can be merged into `%s` again.", pr.BaseBranch)
}

// pushTold edits the notice that the push of a fix or a rebase belongs to, to say what became
// of the push (D140, D141): that it waits for an ack, that it was pushed and who acked it, or
// why it wasn't pushed. The outbox calls it at each of those, so the notice never goes on
// saying that a push waits.
func (s *Service) pushTold(ctx context.Context, p outbox.PullPush, news outbox.PushNews) {
	pr, err := s.q.GetPullRequest(ctx, p.Pull)
	if err != nil || pr.WorkItemID == nil {
		return
	}
	kind := noticeChecks
	if p.Rebase {
		kind = noticeConflicts
	}
	s.notice(ctx, pr, kind, pushNews(pr, p, news))
}

// pushNews is a notice's first lines after its push changed. For a push that waits they say
// what is wrong with the pull request; that a fix or a rebase waits follows (waiting).
func pushNews(pr dbq.PullRequest, p outbox.PullPush, news outbox.PushNews) string {
	what, the := "fix", "the fix for the failing checks "+codeList(p.Checks)
	if p.Rebase {
		what, the = "rebase", fmt.Sprintf("the rebase of `%s` onto `%s`", pr.HeadBranch, pr.BaseBranch)
	}
	switch news {
	case outbox.PushWaits:
		if p.Rebase {
			return gfm.Title("🔀", "This branch can no longer be merged") +
				fmt.Sprintf("The default branch moved, and `%s` can no longer be merged into `%s`.", pr.HeadBranch, pr.BaseBranch) +
				rebaseSteps(1, " waits for an ack")
		}
		return checksFailed(pr, p.Onto, p.Checks) + fixSteps(1, " waits for an ack")
	case outbox.PushDone:
		if p.Rebase {
			return rebasePushed(pr, p)
		}
		return fixPushed(pr, p)
	case outbox.PushFailed:
		if p.Moved {
			return gfm.Title("⚠️", "The "+what+" wasn't pushed") + fmt.Sprintf("Someone else pushed to `%s`, so Zunft didn't push %s over their commits.", pr.HeadBranch, the)
		}
		return gfm.Title("⚠️", "The "+what+" wasn't pushed") + fmt.Sprintf("Zunft couldn't push %s. It stays in Zunft, where an engineer can have it pushed again.", the)
	case outbox.PushDropped:
		return gfm.Title("🚫", "The "+what+" was dropped") + fmt.Sprintf("An engineer dropped %s in Zunft. Nothing was pushed.", the)
	case outbox.PushSentBack:
		return gfm.Title("↩️", "The "+what+" went back to the Engineer") + fmt.Sprintf("An engineer sent %s back to Zunft's Engineer with new input. What comes of it is pushed once an engineer acks it.", the)
	case outbox.PushTakenBack:
		return gfm.Title("↩️", "Zunft took the "+what+" back") + fmt.Sprintf("Someone else pushed to `%s`, so Zunft took back %s, which waited for an ack.", pr.HeadBranch, the)
	default:
		return gfm.Title("♻️", "A newer version replaces the "+what) + fmt.Sprintf("A newer version of the change replaces %s, which waited for an ack.", the)
	}
}

// checksFailed says which checks failed on a commit, where nobody is fixing them right now.
func checksFailed(pr dbq.PullRequest, sha string, names []string) string {
	if len(names) == 0 {
		return gfm.Title("❌", "Checks failed") + fmt.Sprintf("Checks failed on `%s` at `%s`.", pr.HeadBranch, cut(sha, 8))
	}
	return gfm.Title("❌", "Checks failed") + fmt.Sprintf("Checks failed on `%s` at `%s`: %s.", pr.HeadBranch, cut(sha, 8), codeList(names))
}

// acked names the engineer who acked a push, as part of the sentence that says it was pushed.
// Empty for a push Zunft made on its own, which the list at the notice's end names.
func acked(p outbox.PullPush) string {
	if p.By == "" {
		return ""
	}
	return fmt.Sprintf("; %s acked it in Zunft", p.By)
}

// fixPushed is what the checks comment says once a fix was pushed.
func fixPushed(pr dbq.PullRequest, p outbox.PullPush) string {
	return gfm.Title("🚀", "Zunft pushed a fix") +
		fmt.Sprintf("Zunft pushed a fix for the failing checks %s to `%s` as `%s`%s. CI runs on it now.", codeList(p.Checks), pr.HeadBranch, cut(p.Head, 8), acked(p)) +
		quoted(p.Summary) + fixSteps(2, "")
}

// rebasePushed is what the conflicts comment says once the rebased branch was pushed.
func rebasePushed(pr dbq.PullRequest, p outbox.PullPush) string {
	return gfm.Title("🚀", "Zunft rebased this branch") +
		fmt.Sprintf("Zunft rebased `%s` onto the current `%s` and pushed it as `%s`%s. Its commits replace the ones that were here.", pr.HeadBranch, pr.BaseBranch, cut(p.Head, 8), acked(p)) +
		quoted(p.Summary) + rebaseSteps(2, "")
}

// waiting is what a notice says, after its first lines, while the push of a fix or a rebase
// of its kind waits for an engineer's ack: that it does, why Zunft didn't push it on its own
// where it knows, and where to decide (D141). It is read anew at every edit of the notice, so
// a look at the checks that rewrites the notice keeps it, and it goes with the push.
func (s *Service) waiting(ctx context.Context, pr dbq.PullRequest, kind noticeKind) string {
	if s.outbox == nil || pr.WorkItemID == nil {
		return ""
	}
	p, err := s.outbox.WaitingPush(ctx, *pr.WorkItemID)
	if err != nil {
		s.log.Warn("github: the push that waits for an ack", "pull", pr.Number, "err", err)
		return ""
	}
	if p == nil || p.Pull != pr.ID || p.Rebase != (kind == noticeConflicts) {
		return ""
	}
	what := "A fix"
	if p.Rebase {
		what = "A rebase"
	}
	text := fmt.Sprintf("**%s by Zunft's Engineer waits for an engineer's ack in Zunft** before it is pushed", what)
	switch p.Because {
	case outbox.WaitsChecksPass:
		text += ", because the checks were run again and don't fail any more"
	case outbox.WaitsBranchMoved:
		text += fmt.Sprintf(", because someone else pushed to `%s` since", pr.HeadBranch)
	case outbox.WaitsPushesUsed:
		text += fmt.Sprintf(", because Zunft made its %d pushes without an ack on this pull request", outbox.MaxAutoPushes)
	case outbox.WaitsOthersCommits:
		text += fmt.Sprintf(", because `%s` carries commits that aren't Zunft's, and a rebase replaces them", pr.HeadBranch)
	}
	text += "."
	if p.Link != "" {
		text += fmt.Sprintf(" [Open the task in Zunft](%s)", p.Link)
	}
	return gfm.Important(text)
}

// ownPushes is how a notice ends: the pushes of its kind that Zunft made onto the pull request
// without an ack, each with its number among all of them, and how many Zunft makes (D140). The
// number stays true in a notice that isn't edited when the other one gains a push. Empty while
// there are none of its kind.
func (s *Service) ownPushes(ctx context.Context, pr dbq.PullRequest, kind noticeKind) string {
	if s.outbox == nil || pr.WorkItemID == nil || pr.AutoPushes == 0 {
		return ""
	}
	pushes, err := s.outbox.OwnPushes(ctx, *pr.WorkItemID)
	if err != nil {
		s.log.Warn("github: the pushes Zunft made without an ack", "pull", pr.Number, "err", err)
		return ""
	}
	// The pull request's own: a task's earlier pull request had its own.
	if n := int(pr.AutoPushes); len(pushes) > n {
		pushes = pushes[len(pushes)-n:]
	}
	var b strings.Builder
	for i, p := range pushes {
		nth := fmt.Sprintf("(push %d of at most %d)", i+1, outbox.MaxAutoPushes)
		switch {
		case kind == noticeChecks && !p.Rebase:
			fmt.Fprintf(&b, "\n- `%s`: a fix for the failing checks %s %s", cut(p.Head, 8), codeList(p.Checks), nth)
		case kind == noticeConflicts && p.Rebase:
			fmt.Fprintf(&b, "\n- `%s`: the branch rebased onto `%s` %s", cut(p.Head, 8), pr.BaseBranch, nth)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	rule := fmt.Sprintf("Zunft makes at most %d such pushes on a pull request, fixes for failing checks and rebases together. After that, a push waits for an engineer's ack in Zunft.", outbox.MaxAutoPushes)
	if int(pr.AutoPushes) >= outbox.MaxAutoPushes {
		rule = fmt.Sprintf("Zunft has made its %d such pushes on this pull request, fixes for failing checks and rebases together. The next push waits for an engineer's ack in Zunft.", outbox.MaxAutoPushes)
	}
	return "\n\n---\n**Pushed by Zunft without an engineer's ack:**" + b.String() + gfm.Small(rule)
}

// codeList names checks as code, joined with commas.
func codeList(names []string) string {
	if len(names) == 0 {
		return "of this pull request"
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "`" + n + "`"
	}
	return strings.Join(out, ", ")
}

// quoted is the Engineer's summary of a change, folded under a notice's first lines.
func quoted(summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	if len(summary) > 1500 {
		summary = strings.ToValidUTF8(summary[:1500], "") + "…"
	}
	return gfm.Fold("What the Engineer changed", gfm.Quote(summary))
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
