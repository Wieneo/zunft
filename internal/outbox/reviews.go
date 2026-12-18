package outbox

import (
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
	"zunft/internal/githubapp"
	"zunft/internal/qa"
)

// Posting QA's reviews on pull requests (step 5b): the latest review of a person's pull request
// waits in the Inbox, editable until the ack (D31); after it, the App posts it as a review that
// only comments, naming the engineer (D34).

// ProposeReview proposes posting the latest review of a review request, if it's about an open
// pull request on GitHub and wasn't proposed yet. It supersedes older pending reviews of the same
// pull request. Without the App, or for a review request made in Zunft, it does nothing.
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
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return nil, err
	}
	var out *Item
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		o, err := q.InsertReviewOutboxItem(ctx, dbq.InsertReviewOutboxItemParams{
			Title: fmt.Sprintf("Post QA's review on %s#%d", repo.Name, pr.Number), Target: repo.Name,
			ReviewID: &rv.ID, ReviewRequestID: &reviewRequestID, RunID: rv.RunID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			o, err = q.OutboxItemForReview(ctx, &rv.ID) // proposed meanwhile
		} else if err == nil {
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
	link := ""
	if s.baseURL != "" {
		link = fmt.Sprintf("%s/work/reviews/%s", s.baseURL, rr.ID)
	}
	url, err := s.github.CreateReview(ctx, r, int(pr.Number), rr.Head, reviewBody(review, rest, ocr, by, link), inline)
	if githubapp.Unprocessable(err) && len(inline) > 0 {
		// The diff moved on since: every comment goes into the text.
		url, err = s.github.CreateReview(ctx, r, int(pr.Number), rr.Head, reviewBody(review, review.Comments, ocr, by, link), nil)
	}
	if err != nil {
		return "", fmt.Errorf("posting the review: %w", err)
	}
	if url == "" {
		url = pr.Url
	}
	return fmt.Sprintf("Posted QA's review on pull request #%d: %s", pr.Number, url), nil
}

var verdictWords = map[string]string{
	"approve": "looks good", "comment": "comments", "request_changes": "changes suggested",
}

// verdictEmoji: one short sign for each verdict, so a GitHub notification reads at a glance.
var verdictEmoji = map[string]string{
	"approve": "✅", "comment": "💬", "request_changes": "🛠️",
}

// reviewBody is the review's text on GitHub: the verdict in words (the review itself only
// comments), the summary, missing tests, comments that couldn't go on a line, and who approved
// posting it. ocr: the OpenCodeReview pass's findings were merged into the review (D134).
func reviewBody(rv qa.Review, rest []qa.Comment, ocr bool, by, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Zunft's QA review: %s %s**\n\n%s\n", verdictEmoji[rv.Verdict], verdictWords[rv.Verdict], rv.Summary)
	if len(rv.MissingTests) > 0 {
		b.WriteString("\n**🧪 Missing tests**\n\n")
		for _, t := range rv.MissingTests {
			b.WriteString("- " + t + "\n")
		}
	}
	if len(rest) > 0 {
		b.WriteString("\n**More comments** (on lines outside this pull request's changes)\n\n")
		for _, c := range rest {
			fmt.Fprintf(&b, "- `%s:%d` **%s:** %s\n", c.Path, c.Line, c.Severity, c.Body)
		}
	}
	b.WriteString("\n---\n")
	who := "an engineer"
	if by != "" {
		who = by
	}
	voices := "Drafted by Zunft's QA agent"
	if ocr {
		voices = "Drafted by Zunft's QA agent, with a second opinion from the OpenCodeReview pass"
	}
	fmt.Fprintf(&b, "<sub>%s; %s approved posting it in Zunft.", voices, who)
	if link != "" {
		fmt.Fprintf(&b, " [The review in Zunft](%s)", link)
	}
	b.WriteString("</sub>\n")
	return b.String()
}
