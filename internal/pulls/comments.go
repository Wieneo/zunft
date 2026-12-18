package pulls

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
	"zunft/internal/outbox"
	"zunft/internal/runs"
)

// noticeKind is which of a pull request's two notices a comment belongs to: the one about its
// failing checks, or the one about a merge conflict (D97, D133). Each pull request keeps one
// comment of each, edited in place, so a new failure or a new conflict never adds one. What
// Zunft does on the pull request on its own is said there too (D140): a fix it pushed without
// an ack in the one about checks, a rebase in the one about conflicts.
type noticeKind int

const (
	noticeChecks noticeKind = iota
	noticeConflicts
)

// notice posts or updates a pull request's comment of a kind, with the GitHub App, where it
// covers the repository. The pull request's row carries the comment's id: the first notice posts
// the comment and keeps the id, later ones edit it. Only Zunft's own pull requests reach it. A
// refusal is only logged — the task shows the same, and the next look tries again. Every notice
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
	body += s.ownPushes(ctx, pr, kind)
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
func checksNotice(pr dbq.PullRequest, failures []runs.CheckFailure) string {
	var b strings.Builder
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
	return b.String()
}

// checksGreen is what the checks comment is edited to when the failure is gone (D127).
func checksGreen(pr dbq.PullRequest, sha string) string {
	return fmt.Sprintf("Checks pass on `%s` at `%s`.", pr.HeadBranch, cut(sha, 8))
}

// conflictNotice is what a pull request's conflicts comment says when its rebase starts (D133):
// the default branch moved and the merge stands on the files, and the Engineer is on it.
func conflictNotice(files []byte) string {
	var names []string
	_ = json.Unmarshal(files, &names)
	var b strings.Builder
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
	return b.String()
}

// conflictCleared is what the conflicts comment is edited to when the branch merges again.
func conflictCleared(pr dbq.PullRequest) string {
	return fmt.Sprintf("The branch can be merged into `%s` again.", pr.BaseBranch)
}

// ownPush tells a pull request that Zunft pushed onto it without an ack (D140): the notice the
// push belongs to is edited to say what was pushed, with the Engineer's summary. The outbox
// calls it once the push is recorded.
func (s *Service) ownPush(ctx context.Context, pullID, item uuid.UUID) {
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if err != nil || pr.WorkItemID == nil || s.outbox == nil {
		return
	}
	pushes, err := s.outbox.OwnPushes(ctx, *pr.WorkItemID)
	if err != nil {
		s.log.Warn("github: the pushes Zunft made without an ack", "pull", pr.Number, "err", err)
		return
	}
	for _, p := range pushes {
		if p.Item != item {
			continue
		}
		kind, body := noticeChecks, fixPushed(pr, p)
		if p.Rebase {
			kind, body = noticeConflicts, rebasePushed(pr, p)
		}
		s.notice(ctx, pr, kind, body)
	}
}

// fixPushed is what the checks comment says once Zunft pushed a fix without an ack.
func fixPushed(pr dbq.PullRequest, p outbox.OwnPush) string {
	return fmt.Sprintf("Zunft pushed a fix for the failing checks %s to `%s` as `%s`. CI runs on it now.", codeList(p.Checks), pr.HeadBranch, cut(p.Head, 8)) + quoted(p.Summary)
}

// rebasePushed is what the conflicts comment says once Zunft pushed the rebased branch without
// an ack.
func rebasePushed(pr dbq.PullRequest, p outbox.OwnPush) string {
	return fmt.Sprintf("Zunft rebased `%s` onto the current `%s` and pushed it as `%s`. Its commits replace the ones that were here.", pr.HeadBranch, pr.BaseBranch, cut(p.Head, 8)) + quoted(p.Summary)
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
	return "\n\n---\nPushed by Zunft without an engineer's ack:" + b.String() + "\n\n" + rule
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

// quoted is the Engineer's summary of a change as a quote under a notice's first lines.
func quoted(summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	if len(summary) > 1500 {
		summary = strings.ToValidUTF8(summary[:1500], "") + "…"
	}
	return "\n\n> " + strings.ReplaceAll(summary, "\n", "\n> ")
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
