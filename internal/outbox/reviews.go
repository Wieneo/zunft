package outbox

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/gfm"
	"zunft/internal/githubapp"
	"zunft/internal/qa"
)

// Posting QA's reviews on pull requests (step 5b): the latest review of a person's pull request
// waits in the Inbox, editable until the ack (D31); after it, the App posts it as a review that
// only comments, naming the engineer (D34). Once a review of a pull request is on GitHub, Zunft
// keeps it current on its own (D146): QA's review of new commits is posted without another
// ack, by rewriting the review that is there.

// ProposeReview proposes posting the latest review of a review request, if it's about an open
// pull request on GitHub and wasn't proposed yet. It supersedes older pending reviews of the same
// pull request. Without the App, or for a review request made in Zunft, it does nothing. A
// review of commits that aren't the pull request's head any more isn't proposed: the head is
// reviewed next (D146). Where a review of the pull request is on GitHub already, the item is
// acked by Zunft itself.
func (s *Service) ProposeReview(ctx context.Context, reviewRequestID uuid.UUID) (*Item, error) {
	if s.github == nil {
		return nil, nil
	}
	pr, err := s.q.PullRequestForReviewRequest(ctx, &reviewRequestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil || pr.State != enum.PullOpen {
		return nil, err
	}
	rv, err := s.q.LatestReviewForRequest(ctx, &reviewRequestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if o, err := s.q.OutboxItemForReview(ctx, &rv.ID); err == nil {
		it := s.itemFrom(ctx, o)
		return &it, nil
	}
	rr, err := s.q.GetReviewRequest(ctx, reviewRequestID)
	if err != nil {
		return nil, err
	}
	if pr.HeadSha != "" && pr.HeadSha != rr.Head {
		return nil, nil // new commits came while it was made
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return nil, err
	}
	var out *Item
	created := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.InsertReviewOutboxItem(ctx, dbq.InsertReviewOutboxItemParams{
			Title: fmt.Sprintf("Post QA's review on %s#%d", repo.Name, pr.Number), Target: repo.Name,
			ReviewID: &rv.ID, ReviewRequestID: &reviewRequestID, RunID: rv.RunID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			o, err = q.OutboxItemForReview(ctx, &rv.ID) // proposed meanwhile
		} else if err == nil {
			created = true
			if _, err = q.SupersedeReviewOutboxItems(ctx, dbq.SupersedeReviewOutboxItemsParams{ReviewRequestID: &reviewRequestID, Keep: o.ID}); err == nil {
				err = core.WriteAudit(ctx, q, core.SystemActor(), "outbox.propose", o.ID.String(), map[string]any{"title": o.Title})
			}
		}
		if err != nil {
			return err
		}
		it := s.itemFrom(ctx, o)
		out = &it
		return nil
	})
	if err != nil || !created || pr.ReviewID == 0 {
		return out, err
	}
	if acked, err := s.ackReviewItself(ctx, out.ID, pr); err != nil {
		s.log.Warn("outbox: updating the review without an ack", "item", out.ID, "err", err)
	} else if acked != nil {
		return acked, nil
	}
	return out, nil
}

// ackReviewItself acks the post of a review itself: an engineer acked the first review of the
// pull request, and this one replaces it in place (D146). nil when an engineer was quicker.
func (s *Service) ackReviewItself(ctx context.Context, id uuid.UUID, pr dbq.PullRequest) (*Item, error) {
	var out *Item
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.AutoAckOutboxItem(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return errAlreadyDecided
		}
		if err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, core.SystemActor(), "outbox.ack", o.ID.String(), map[string]any{
			"title": o.Title, "withoutAck": true, "review": true, "pullRequest": pr.Number,
		}); err != nil {
			return err
		}
		v := s.itemFrom(ctx, o)
		out = &v
		return s.queue.EnqueueOutbox(ctx, tx, o.ID)
	})
	if errors.Is(err, errAlreadyDecided) {
		return nil, nil
	}
	return out, err
}

// WithdrawReviewPosts retires a review request's pending posts of a review: their pull request
// ended, merged or closed, so nothing is left to post on (D131). Each withdrawn item is audited as
// Zunft; an audit that fails is logged, the withdrawal stands.
func (s *Service) WithdrawReviewPosts(ctx context.Context, reviewRequestID uuid.UUID, reason string) error {
	ids, err := s.q.WithdrawReviewPosts(ctx, dbq.WithdrawReviewPostsParams{ReviewRequestID: &reviewRequestID, Reason: reason})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := core.WriteAudit(ctx, s.q, core.SystemActor(), "outbox.withdraw", id.String(), map[string]any{"reason": reason}); err != nil {
			s.log.Warn("outbox: audit", "item", id, "err", err)
		}
	}
	return nil
}

// Review returns the review an item posts.
func (s *Service) Review(ctx context.Context, id uuid.UUID) (qa.Review, error) {
	o, err := s.q.GetOutboxItem(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && o.ReviewID == nil {
		return qa.Review{}, core.ErrNotFound
	}
	if err != nil {
		return qa.Review{}, err
	}
	rv, err := s.q.GetReview(ctx, *o.ReviewID)
	return qa.ReviewFrom(rv), err
}

// EditReview changes QA's draft before it's posted, while it waits for an ack (D31).
func (s *Service) EditReview(ctx context.Context, by core.User, id uuid.UUID, in qa.ReviewInput) (qa.Review, error) {
	in.Normalize()
	if problems := in.Problems(qa.PersonLimits); len(problems) > 0 {
		return qa.Review{}, core.Invalid("Fix these: " + strings.Join(problems, "; ") + ".")
	}
	comments, _ := json.Marshal(in.Comments)
	missing, _ := json.Marshal(in.MissingTests)
	var out qa.Review
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.LockOutboxItem(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return core.ErrNotFound
		}
		if err != nil {
			return err
		}
		if o.Kind != enum.OutboxPostReview || o.ReviewID == nil {
			return core.Invalid("This item doesn't post a review.")
		}
		if o.Status != enum.OutboxPending {
			return core.Invalid("This review was decided already; it can't be changed any more.")
		}
		rv, err := q.UpdateReviewDraft(ctx, dbq.UpdateReviewDraftParams{
			ID: *o.ReviewID, Verdict: in.Verdict, Summary: in.Summary, Comments: comments, MissingTests: missing, EditedBy: &by.ID,
		})
		if err != nil {
			return err
		}
		out = qa.ReviewFrom(rv)
		return core.WriteAudit(ctx, q, core.UserActor(by), "review.edit", rv.ID.String(), map[string]any{
			"outbox": id, "verdict": in.Verdict, "comments": len(in.Comments),
		})
	})
	return out, err
}

// postReview posts an acked review on its pull request: comments on lines of the diff inline,
// the others in the review's text.
func (s *Service) postReview(ctx context.Context, o dbq.OutboxItem) (string, error) {
	if s.github == nil {
		return "", errors.New("there's no GitHub App to post with")
	}
	if o.ReviewID == nil || o.ReviewRequestID == nil {
		return "", errors.New("the item has no review")
	}
	rv, err := s.q.GetReview(ctx, *o.ReviewID)
	if err != nil {
		return "", err
	}
	review := qa.ReviewFrom(rv)
	// Whether the OpenCodeReview pass ran beside QA (D134): only a review in parts has one, so
	// the review's split tells it.
	ocr := false
	if review.SplitID != nil {
		if tasks, err := s.q.ListParts(ctx, *review.SplitID); err == nil {
			for _, t := range tasks {
				if t.Kind == enum.PartKindOCR {
					ocr = true
					break
				}
			}
		}
	}
	rr, err := s.q.GetReviewRequest(ctx, *o.ReviewRequestID)
	if err != nil {
		return "", err
	}
	pr, err := s.q.PullRequestForReviewRequest(ctx, o.ReviewRequestID)
	if err != nil {
		return "", fmt.Errorf("the review's pull request: %w", err)
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return "", err
	}
	r, ok := s.github.Covers(repo.Remote)
	if !ok {
		return "", fmt.Errorf("%s isn't on the App's GitHub", repo.Name)
	}
	lines, err := s.github.DiffLines(ctx, r, int(pr.Number))
	if err != nil {
		return "", err
	}
	var inline []githubapp.ReviewComment
	var rest []qa.Comment
	for _, c := range review.Comments {
		if lines[c.Path][c.Line] {
			inline = append(inline, githubapp.ReviewComment{Path: c.Path, Line: c.Line, Body: fmt.Sprintf("**%s:** %s", c.Severity, c.Body)})
		} else {
			rest = append(rest, c)
		}
	}
	by := s.itemFrom(ctx, o).DecidedBy
	t := reviewText{review: review, ocr: ocr, by: by, head: rr.Head}
	if s.baseURL != "" {
		t.link = fmt.Sprintf("%s/work/reviews/%s", s.baseURL, rr.ID)
	}
	t.web, _, _ = strings.Cut(pr.Url, "/pull/")
	keep := func(id int64, body string) {
		if err := s.q.SetPostedReview(ctx, dbq.SetPostedReviewParams{ID: pr.ID, ReviewID: id, Head: rr.Head, Body: body, Shown: ReviewShownDone}); err != nil {
			s.log.Warn("outbox: keeping the review that is on GitHub", "pull", pr.Number, "err", err)
		}
	}
	// A review of this pull request is on GitHub: it is rewritten, not added to (D146). A
	// review's comments on lines can't be replaced, so this one's all go into the text.
	if pr.ReviewID != 0 {
		t.rest, t.updated = review.Comments, true
		body := t.body()
		if err := s.github.EditReview(ctx, r, int(pr.Number), pr.ReviewID, body); err != nil {
			return "", fmt.Errorf("updating the review: %w", err)
		}
		keep(pr.ReviewID, body)
		if err := s.reviewNotice(ctx, r, pr, t); err != nil {
			return "", err
		}
		return fmt.Sprintf("Updated QA's review on pull request #%d: %s", pr.Number, pr.Url), nil
	}
	t.rest = rest
	body := t.body()
	id, url, err := s.github.CreateReview(ctx, r, int(pr.Number), rr.Head, body, inline)
	if githubapp.Unprocessable(err) && len(inline) > 0 {
		// The diff moved on since: every comment goes into the text.
		t.rest = review.Comments
		body = t.body()
		id, url, err = s.github.CreateReview(ctx, r, int(pr.Number), rr.Head, body, nil)
	}
	if err != nil {
		return "", fmt.Errorf("posting the review: %w", err)
	}
	keep(id, body)
	if url == "" {
		url = pr.Url
	}
	return fmt.Sprintf("Posted QA's review on pull request #%d: %s", pr.Number, url), nil
}

// reviewNotice tells people of a review Zunft rewrote (D148). GitHub notifies the people on a
// pull request of a new comment or review and never of an edit, so a rewritten review reaches
// nobody. Where it has something to act on, comments or missing tests, Zunft adds one short
// comment that links to it; the one for the commits before is deleted, so a pull request
// carries one at most. A review with nothing to act on leaves none: good news needs no mail.
// The comment not getting through fails the post, which is tried again; the review itself is
// rewritten by then, and rewriting it again changes nothing.
func (s *Service) reviewNotice(ctx context.Context, r githubapp.Repo, pr dbq.PullRequest, t reviewText) error {
	var id int64
	if t.findings() != "" {
		var err error
		if id, err = s.github.Comment(ctx, r, int(pr.Number), t.notice(fmt.Sprintf("%s#pullrequestreview-%d", pr.Url, pr.ReviewID))); err != nil {
			return fmt.Errorf("telling of the rewritten review: %w", err)
		}
	}
	if pr.ReviewNoticeCommentID == 0 && id == 0 {
		return nil
	}
	if pr.ReviewNoticeCommentID != 0 {
		if err := s.github.DeleteComment(ctx, r, pr.ReviewNoticeCommentID); err != nil {
			s.log.Warn("outbox: deleting the comment about the review before", "pull", pr.Number, "err", err)
		}
	}
	if err := s.q.SetReviewNoticeComment(ctx, dbq.SetReviewNoticeCommentParams{ID: pr.ID, CommentID: id}); err != nil {
		s.log.Warn("outbox: keeping the comment about the review", "pull", pr.Number, "err", err)
	}
	return nil
}

// ReviewShownDone is what a pull request's review_shown says while the review on GitHub shows
// the review itself, and nothing about a newer one under way.
const ReviewShownDone = "done"

var verdictWords = map[string]string{
	"approve": "looks good", "comment": "comments", "request_changes": "changes suggested",
}

// verdictEmoji: one short sign for each verdict, so a GitHub notification reads at a glance.
var verdictEmoji = map[string]string{
	"approve": "✅", "comment": "💬", "request_changes": "🛠️",
}

// reviewText is a review as its text on GitHub says it (D147): the verdict in words in the
// headline (the review itself only comments) with the commit reviewed, the summary, missing
// tests, the comments that aren't on a line, and in small print who drafted it and that Zunft
// keeps it current.
type reviewText struct {
	review qa.Review
	// rest are the comments that go into the text: those on lines outside the pull request's
	// changes, or all of them where none can go on a line.
	rest []qa.Comment
	// ocr: the OpenCodeReview pass's findings were merged into the review (D134).
	ocr bool
	// by acked posting it; empty for a review Zunft posted on its own.
	by string
	// link opens the review in Zunft; web is the repository's page, for links to lines.
	link, web string
	// head is the commit reviewed.
	head string
	// updated: it replaces an earlier review in place, after new commits (D146).
	updated bool
}

func (t reviewText) body() string {
	rv := t.review
	var b strings.Builder
	b.WriteString(gfm.Title(verdictEmoji[rv.Verdict], "Zunft's QA review: "+verdictWords[rv.Verdict]))
	if t.head != "" {
		fmt.Fprintf(&b, "<sub>Of `%s`.</sub>\n\n", short(t.head))
	}
	b.WriteString(strings.TrimSpace(rv.Summary) + "\n")
	if len(rv.MissingTests) > 0 {
		b.WriteString("\n**🧪 Missing tests**\n\n")
		for _, m := range rv.MissingTests {
			b.WriteString("- " + m + "\n")
		}
	}
	if len(t.rest) > 0 {
		if t.updated {
			b.WriteString("\n**Comments**\n\n")
		} else {
			b.WriteString("\n**More comments** (on lines outside this pull request's changes)\n\n")
		}
		for _, c := range t.rest {
			at := fmt.Sprintf("`%s:%d`", c.Path, c.Line)
			if t.web != "" && t.head != "" {
				at = fmt.Sprintf("[%s](%s/blob/%s/%s#L%d)", at, t.web, t.head, c.Path, c.Line)
			}
			fmt.Fprintf(&b, "- %s **%s:** %s\n", at, c.Severity, c.Body)
		}
	}
	b.WriteString("\n---\n")
	voices := "Drafted by Zunft's QA agent"
	if t.ocr {
		voices = "Drafted by Zunft's QA agent, with a second opinion from the OpenCodeReview pass"
	}
	if t.updated {
		fmt.Fprintf(&b, "<sub>%s. Zunft reviewed the new commits on its own and rewrote this review; an engineer acked the first one. Comments on lines are from earlier commits.", voices)
	} else {
		fmt.Fprintf(&b, "<sub>%s; %s approved posting it in Zunft. Zunft reviews new commits on its own and rewrites this review; a new comment says so when it has something to act on.", voices, cmp.Or(t.by, "an engineer"))
	}
	if t.link != "" {
		fmt.Fprintf(&b, " [The review in Zunft](%s)", t.link)
	}
	b.WriteString("</sub>\n")
	return b.String()
}

// findings is what a review has for the author to act on, in words: "2 comments, 1 missing
// test". Empty when it has nothing.
func (t reviewText) findings() string {
	count := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	var parts []string
	if n := len(t.review.Comments); n > 0 {
		parts = append(parts, count(n, "comment"))
	}
	if n := len(t.review.MissingTests); n > 0 {
		parts = append(parts, count(n, "missing test"))
	}
	return strings.Join(parts, ", ")
}

// notice is the comment that tells of a rewritten review, at url (D148). It is what GitHub
// mails, so it stands on its own: the verdict, the commit, the summary and how much there is to
// act on, with the way to the review.
func (t reviewText) notice(url string) string {
	rv := t.review
	var b strings.Builder
	b.WriteString(gfm.Title(verdictEmoji[rv.Verdict], "Zunft's QA reviewed the new commits: "+verdictWords[rv.Verdict]))
	if t.head != "" {
		fmt.Fprintf(&b, "<sub>Of `%s`.</sub>\n\n", short(t.head))
	}
	fmt.Fprintf(&b, "%s\n\n**%s** in [Zunft's review](%s).\n", strings.TrimSpace(rv.Summary), t.findings(), url)
	b.WriteString("\n---\n<sub>Zunft rewrote its review of this pull request in place, and GitHub sends no notification for an edit: this comment is the notification. Zunft takes it away when a newer review replaces it.</sub>\n")
	return b.String()
}
