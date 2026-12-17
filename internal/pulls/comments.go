package pulls

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// noticeKind is which of a pull request's two notices a comment belongs to: the one about its
// failing checks, or the one about a merge conflict (D97, D133). Each pull request keeps one
// comment of each, edited in place, so a new failure or a new conflict never adds one.
type noticeKind int

const (
	noticeChecks noticeKind = iota
	noticeConflicts
)

// notice posts or updates a pull request's comment of a kind, with the GitHub App, where it
// covers the repository. The pull request's row carries the comment's id: the first notice posts
// the comment and keeps the id, later ones edit it. Only Zunft's own pull requests reach it. A
// refusal is only logged — the task shows the same, and the next look tries again.
func (s *Service) notice(ctx context.Context, pr dbq.PullRequest, kind noticeKind, body string) {
	if s.app == nil {
		return
	}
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

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
