package pulls

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/gfm"
	"zunft/internal/outbox"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// QA's review of a person's pull request stays current (D146). An engineer acks the first one
// before it is posted. After that Zunft reviews new commits on its own and rewrites the review
// that is on GitHub, without another ack; while the new review is made, the review says so. A
// review is always of its request's head: commits pushed while one runs are reviewed after it,
// which the sweep sees to, as it does to a review that failed or was held back.

// ownChange is why a pull request isn't reviewed on GitHub: QA saw its head before the ack.
const ownChange = "it carries a task's change, which QA reviewed before the ack"

// reviewable says whether QA reviews an open pull request at its head, and why not: a draft
// waits until it's ready, QA may be switched off, and a head that is a task's change as QA
// reviewed it before the ack isn't reviewed a second time, whoever opened the pull request
// (D124).
func (s *Service) reviewable(ctx context.Context, row dbq.PullRequest) (bool, string, error) {
	if row.WorkItemID != nil {
		own, err := s.q.OwnPushedBranch(ctx, dbq.OwnPushedBranchParams{RepoID: row.RepoID, Branch: row.HeadBranch})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, "", err
		}
		if err == nil && own.Reviewed && own.HeadSha == row.HeadSha {
			return false, ownChange, nil
		}
		// The same while the push's own record isn't finished: GitHub's event can be quicker.
		reviewed, err := s.q.ReviewedChangeAt(ctx, dbq.ReviewedChangeAtParams{WorkItemID: *row.WorkItemID, HeadSha: row.HeadSha})
		if err != nil {
			return false, "", err
		}
		if reviewed {
			return false, ownChange, nil
		}
	}
	switch {
	case row.Draft:
		return false, "is a draft: QA reviews it once it's ready", nil
	case !s.runs.RoleOn(runs.RoleQA):
		return false, "QA is switched off", nil
	}
	return true, "", nil
}

// Reviews sees to the open pull requests whose head isn't the commit QA reviewed last, once a
// minute (D146): it starts QA on the head where no review of the pull request runs, and has the
// review on GitHub say where the new one stands.
func (s *Service) Reviews(ctx context.Context) error {
	rows, err := s.q.PullRequestsBehindTheirReview(ctx)
	if err != nil {
		return err
	}
	for _, pr := range rows {
		if err := s.reviewHead(ctx, pr); err != nil {
			s.log.Warn("github: review a pull request's new commits", "pull", pr.Number, "err", err)
		}
		s.reviewShown(ctx, pr.ID)
	}
	return nil
}

// reviewHead starts QA on a pull request's head, if that isn't the commit its review request
// is at and no review of it runs.
func (s *Service) reviewHead(ctx context.Context, pr dbq.PullRequest) error {
	if pr.ReviewRequestID == nil {
		return nil
	}
	rr, err := s.q.GetReviewRequest(ctx, *pr.ReviewRequestID)
	if err != nil || rr.Head == pr.HeadSha {
		return err
	}
	if ok, _, err := s.reviewable(ctx, pr); err != nil || !ok {
		return err
	}
	_, err = s.qa.ReviewPull(ctx, pr.ID, qa.ReviewRequestInput{Title: pr.Title, Description: rr.Description, Base: pr.BaseBranch, Head: pr.HeadSha})
	var invalid *core.ValidationError
	if errors.As(err, &invalid) {
		return nil // a review runs, or the pull request can't be reviewed as it is
	}
	return err
}

// reviewShown has the review Zunft posted on a pull request say where QA is with commits that
// came after it: above the review, which is folded, a few lines say that QA reviews them, how
// far a review in parts is, or why there is none. Once the review is of the head again, it shows
// only itself. Nothing is written where the review says it already.
func (s *Service) reviewShown(ctx context.Context, pullID uuid.UUID) {
	if s.app == nil {
		return
	}
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if err != nil || pr.ReviewID == 0 || pr.ReviewRequestID == nil || pr.State != enum.PullOpen {
		return
	}
	shown, above := s.reviewStanding(ctx, pr)
	if shown == "" || shown == pr.ReviewShown {
		return
	}
	body := pr.ReviewBody
	if shown != outbox.ReviewShownDone {
		body = above + gfm.Fold(fmt.Sprintf("The review of `%s`", cut(pr.ReviewHead, 8)), pr.ReviewBody)
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		s.log.Warn("github: the review on a pull request", "pull", pr.Number, "err", err)
		return
	}
	r, ok := s.app.Covers(repo.Remote)
	if !ok {
		return
	}
	if err := s.app.EditReview(ctx, r, int(pr.Number), pr.ReviewID, body); err != nil {
		s.log.Warn("github: update the review on a pull request", "pull", pr.Number, "err", err)
		return
	}
	if err := s.q.SetReviewShown(ctx, dbq.SetReviewShownParams{ID: pr.ID, Shown: shown}); err != nil {
		s.log.Warn("github: keep what the review on a pull request says", "pull", pr.Number, "err", err)
	}
}

// reviewStanding is where QA is with a pull request's head, for the review on GitHub: a short
// key that changes when the lines above the review should, and those lines. The key is
// outbox.ReviewShownDone when the review on GitHub is of the head; empty when Zunft can't tell.
func (s *Service) reviewStanding(ctx context.Context, pr dbq.PullRequest) (string, string) {
	if pr.HeadSha == pr.ReviewHead {
		return outbox.ReviewShownDone, ""
	}
	head := cut(pr.HeadSha, 8)
	rr, err := s.qa.ReviewRequest(ctx, *pr.ReviewRequestID)
	if err != nil {
		s.log.Warn("github: where the review of a pull request stands", "pull", pr.Number, "err", err)
		return "", ""
	}
	reviewing := func(progress string) (string, string) {
		// Always an edit of the review that is there, so the mark may move.
		text := gfm.Title(gfm.AtWork("🔍", s.moving(true)), "Zunft's QA is reviewing the new commits") +
			fmt.Sprintf("Now at `%s`. This review is rewritten when the new one is done.", head)
		if progress != "" {
			text += "\n\n" + progress
		}
		return "reviewing:" + pr.HeadSha + ":" + progress, text
	}
	failed := func(why string) (string, string) {
		return "failed:" + pr.HeadSha + ":" + why, gfm.Title("⚠️", "Zunft's QA couldn't review the new commits") +
			fmt.Sprintf("Now at `%s`. %s An engineer can start the review again in Zunft.", head, why)
	}
	if rr.Head != pr.HeadSha {
		switch ok, why, err := s.reviewable(ctx, pr); {
		case err != nil:
			return "", ""
		case !ok && why == ownChange:
			return "own:" + pr.HeadSha, gfm.Title("⏸️", "New commits, reviewed in Zunft") +
				fmt.Sprintf("Now at `%s`: a change by Zunft's Engineer, which QA reviewed before it was pushed.", head)
		case !ok:
			return "waits:" + pr.HeadSha + ":" + why, gfm.Title("⏸️", "New commits wait for Zunft's QA") +
				fmt.Sprintf("Now at `%s`. Zunft's QA doesn't review them yet: %s.", head, map[bool]string{true: "the pull request is a draft", false: "QA is switched off"}[pr.Draft])
		}
		return reviewing("") // it starts once the review that runs has ended
	}
	// The review of the head: its newest attempt, in parts or in one run.
	if c := rr.Split; c != nil && (rr.LatestRun == nil || c.CreatedAt.After(rr.LatestRun.CreatedAt)) {
		switch c.Status {
		case enum.SplitRunning:
			done := 0
			for _, p := range c.Parts {
				if p.Status == enum.PartDone {
					done++
				}
			}
			return reviewing(fmt.Sprintf("%s %d of %d parts reviewed", gfm.Bar(done, len(c.Parts)), done, len(c.Parts)))
		case enum.SplitDone:
			if rr.Review != nil && rr.Review.SplitID != nil && *rr.Review.SplitID == c.ID {
				return s.reviewHeld(ctx, pr, *rr.Review, reviewing, failed)
			}
		}
		return failed(cmp.Or(c.Error, "The review in parts didn't finish."))
	}
	run := rr.LatestRun
	switch {
	case run == nil || run.Status.Active():
		return reviewing("")
	case run.Status == enum.RunSucceeded && rr.Review != nil && rr.Review.RunID != nil && *rr.Review.RunID == run.ID:
		return s.reviewHeld(ctx, pr, *rr.Review, reviewing, failed)
	}
	return failed("The review's run didn't hand in a review.")
}

// reviewHeld is where a finished review of the head stands that isn't on GitHub: on its way
// there, or held back in Zunft.
func (s *Service) reviewHeld(ctx context.Context, pr dbq.PullRequest, rv qa.Review, reviewing func(string) (string, string), failed func(string) (string, string)) (string, string) {
	o, err := s.q.OutboxItemForReview(ctx, &rv.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return reviewing("") // it is proposed in a moment
	case err != nil:
		return "", ""
	}
	switch o.Status {
	case enum.OutboxAcked, enum.OutboxRunning, enum.OutboxDone:
		return reviewing("")
	case enum.OutboxFailed:
		return failed("Its review is made, and posting it here failed.")
	}
	return "held:" + pr.HeadSha + ":" + string(o.Status), gfm.Title("⏸️", "A new review waits in Zunft") +
		fmt.Sprintf("Zunft's QA reviewed the new commits, now at `%s`. That review isn't posted here: an engineer decides on it in Zunft.", cut(pr.HeadSha, 8))
}
