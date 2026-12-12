package runs

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

type ReviewRequest struct {
	ID uuid.UUID `json:"id"`
	// CaseID is the case the review belongs to (D101).
	CaseID      uuid.UUID `json:"caseId"`
	Repo        Repo      `json:"repo"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Base        string    `json:"base" doc:"Branch, tag or commit the change starts from"`
	Head        string    `json:"head" doc:"Branch, tag or commit with the change"`
	CreatedAt   time.Time `json:"createdAt"`
	// The latest run of its own, the latest case (a review split into parts) and the latest
	// review, if any. Neither run nor case: the worker is planning the review.
	LatestRun *Run    `json:"latestRun"`
	Split     *Split  `json:"split"`
	Review    *Review `json:"review"`
	// The pull request on GitHub it's for, if any (step 5b).
	PullRequest *PullRequest `json:"pullRequest"`
}

type ReviewRequestInput struct {
	RepoID      uuid.UUID
	Title       string
	Description string
	Base        string
	Head        string
}

// CreateReviewRequest stores the request and starts a QA run for it.
func (s *Service) CreateReviewRequest(ctx context.Context, by core.User, in ReviewRequestInput) (ReviewRequest, error) {
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	in.Base, in.Head = strings.TrimSpace(in.Base), strings.TrimSpace(in.Head)
	switch {
	case in.Title == "" || len(in.Title) > 200:
		return ReviewRequest{}, core.Invalid("Title must be 1 to 200 characters.")
	case len(in.Description) > 20000:
		return ReviewRequest{}, core.Invalid("Description must be at most 20,000 characters.")
	case !ValidRef(in.Base):
		return ReviewRequest{}, core.Invalid("Base must be a branch, tag or commit.")
	case !ValidRef(in.Head):
		return ReviewRequest{}, core.Invalid("Head must be a branch, tag or commit.")
	}
	if !s.RoleOn(RoleQA) {
		return ReviewRequest{}, s.OffErr(RoleQA)
	}
	repo, err := s.Repo(ctx, in.RepoID)
	if err != nil {
		return ReviewRequest{}, err
	}
	var id uuid.UUID
	err = dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		kase, err := q.InsertCase(ctx, dbq.InsertCaseParams{Kind: "review", Title: in.Title, CreatedBy: &by.ID})
		if err != nil {
			return err
		}
		rr, err := q.InsertReviewRequest(ctx, dbq.InsertReviewRequestParams{
			RepoID: repo.ID, Title: in.Title, Description: in.Description, Base: in.Base, Head: in.Head, CreatedBy: &by.ID, CaseID: kase.ID,
		})
		if err != nil {
			return err
		}
		id = rr.ID
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "review_request.create", rr.ID.String(), map[string]any{"repo": repo.Name}); err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		return s.queue.EnqueueReviewStart(ctx, tx, rr.ID, by.ID, now)
	})
	if err != nil {
		return ReviewRequest{}, err
	}
	return s.ReviewRequest(ctx, id)
}

// ReviewPull reviews a pull request on GitHub (step 5b): with a new review request the first
// time, else with its review request again, at the pull request's current head. No person asked;
// the worker plans it like any review. The pull request's row is locked meanwhile, so two events
// at once make one review request.
func (s *Service) ReviewPull(ctx context.Context, pullID uuid.UUID, in ReviewRequestInput) (uuid.UUID, error) {
	if !s.RoleOn(RoleQA) {
		return uuid.Nil, s.OffErr(RoleQA)
	}
	in.Title, in.Description = clipBytes(strings.TrimSpace(in.Title), 200), clipBytes(strings.TrimSpace(in.Description), 20000)
	if in.Title == "" || !ValidRef(in.Base) || !ValidRef(in.Head) {
		return uuid.Nil, core.Invalid("A pull request needs a title, a base branch and a head commit.")
	}
	var out uuid.UUID
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		pr, err := q.LockPullRequest(ctx, pullID)
		if err != nil {
			return core.NotFound(err)
		}
		var rr dbq.ReviewRequest
		action := "review_request.create"
		if pr.ReviewRequestID == nil {
			kase, err := q.InsertCase(ctx, dbq.InsertCaseParams{Kind: "review", Title: in.Title})
			if err != nil {
				return err
			}
			if rr, err = q.InsertReviewRequest(ctx, dbq.InsertReviewRequestParams{
				RepoID: pr.RepoID, Title: in.Title, Description: in.Description, Base: in.Base, Head: in.Head, CaseID: kase.ID,
			}); err != nil {
				return err
			}
			if err := q.SetPullRequestReviewRequest(ctx, dbq.SetPullRequestReviewRequestParams{ID: pr.ID, ReviewRequestID: &rr.ID}); err != nil {
				return err
			}
		} else {
			action = "review_request.review_again"
			if c, err := q.LatestSplitForRequest(ctx, pr.ReviewRequestID); err == nil && c.Status == "running" {
				return core.Invalid("A review of this pull request is running in parts.")
			}
			if rr, err = q.UpdateReviewRequestHead(ctx, dbq.UpdateReviewRequestHeadParams{
				ID: *pr.ReviewRequestID, Title: in.Title, Description: in.Description, Base: in.Base, Head: in.Head,
			}); err != nil {
				return err
			}
			if _, err := q.ReopenCase(ctx, rr.CaseID); err != nil {
				return err
			}
		}
		out = rr.ID
		if err := core.WriteAudit(ctx, q, core.GitHubActor(), action, rr.ID.String(), map[string]any{"pullRequest": pr.Number, "head": in.Head}); err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		return s.queue.EnqueueReviewStart(ctx, tx, rr.ID, uuid.Nil, now)
	})
	return out, err
}

// clipBytes shortens s to at most n bytes, on a rune boundary, ending with "…" if it cut.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	n -= len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ReviewAgain reviews a review request again. Like the first time, the worker plans it.
func (s *Service) ReviewAgain(ctx context.Context, by core.User, id uuid.UUID) (ReviewRequest, error) {
	if !s.RoleOn(RoleQA) {
		return ReviewRequest{}, s.OffErr(RoleQA)
	}
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		rr, err := q.GetReviewRequest(ctx, id)
		if err != nil {
			return core.NotFound(err)
		}
		if c, err := q.LatestSplitForRequest(ctx, &rr.ID); err == nil && c.Status == "running" {
			return core.Invalid("A review of this change is running in parts. Cancel it first.")
		}
		// A pull request on GitHub is reviewed at its head now (step 5b).
		if pr, err := q.PullRequestForReviewRequest(ctx, &rr.ID); err == nil && pr.HeadSha != "" && pr.HeadSha != rr.Head {
			if _, err := q.UpdateReviewRequestHead(ctx, dbq.UpdateReviewRequestHeadParams{
				ID: rr.ID, Title: clipBytes(pr.Title, 200), Description: rr.Description, Base: pr.BaseBranch, Head: pr.HeadSha,
			}); err != nil {
				return err
			}
		}
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "review_request.review_again", rr.ID.String(), nil); err != nil {
			return err
		}
		if _, err := q.ReopenCase(ctx, rr.CaseID); err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		return s.queue.EnqueueReviewStart(ctx, tx, rr.ID, by.ID, now)
	})
	if err != nil {
		return ReviewRequest{}, err
	}
	return s.ReviewRequest(ctx, id)
}

// insertQARun queues a QA run for a review request: the whole change, or a part of a split
// review.
func (s *Service) insertQARun(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, rr dbq.ReviewRequest, part *uuid.UUID) (Run, error) {
	if !s.RoleOn(RoleQA) {
		return Run{}, s.OffErr(RoleQA)
	}
	r, err := s.Queue(ctx, tx, q, NewRun{Kind: KindReview, Repo: rr.RepoID, By: by, ReviewRequest: &rr.ID, Part: part})
	if err != nil {
		return Run{}, err
	}
	data := map[string]any{"role": RoleQA, "reviewRequest": rr.ID.String()}
	if part != nil {
		data["part"] = part.String()
	}
	return r, core.WriteAudit(ctx, q, actor, "run.start", r.ID.String(), data)
}

func (s *Service) ReviewRequest(ctx context.Context, id uuid.UUID) (ReviewRequest, error) {
	rr, err := s.q.GetReviewRequest(ctx, id)
	if err != nil {
		return ReviewRequest{}, core.NotFound(err)
	}
	return s.reviewRequestFrom(ctx, rr)
}

func (s *Service) ListReviewRequests(ctx context.Context, limit int) ([]ReviewRequest, error) {
	rows, err := s.q.ListReviewRequests(ctx, int32(min(max(limit, 1), 200)))
	if err != nil {
		return nil, err
	}
	out := make([]ReviewRequest, 0, len(rows))
	for _, rr := range rows {
		r, err := s.reviewRequestFrom(ctx, rr)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) reviewRequestFrom(ctx context.Context, rr dbq.ReviewRequest) (ReviewRequest, error) {
	repo, err := s.Repo(ctx, rr.RepoID)
	if err != nil {
		return ReviewRequest{}, err
	}
	out := ReviewRequest{ID: rr.ID, CaseID: rr.CaseID, Repo: repo, Title: rr.Title, Description: rr.Description, Base: rr.Base, Head: rr.Head, CreatedAt: rr.CreatedAt}
	runs, err := s.q.RunsForReviewRequest(ctx, &rr.ID)
	if err != nil {
		return out, err
	}
	if len(runs) > 0 {
		r := RunFrom(runs[0])
		out.LatestRun = &r
	}
	c, err := s.q.LatestSplitForRequest(ctx, &rr.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		v, err := s.splitFrom(ctx, c)
		if err != nil {
			return out, err
		}
		out.Split = &v
	}
	if pr, err := s.q.PullRequestForReviewRequest(ctx, &rr.ID); err == nil {
		p := PullRequestFrom(pr)
		out.PullRequest = &p
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	rv, err := s.q.LatestReviewForRequest(ctx, &rr.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		v := ReviewFrom(rv)
		out.Review = &v
	}
	return out, nil
}

// reviewChange is the change a review request asks about.
func (s *Service) reviewChange(ctx context.Context, run Run, _ Repo) (string, string, error) {
	rr, err := s.q.GetReviewRequest(ctx, *run.ReviewRequestID)
	return rr.Base, rr.Head, err
}

// briefReview fills a QA run's briefing for a review request. A part of a split review, and its
// synthesis, have prompts of their own.
func (s *Service) briefReview(ctx context.Context, run Run, _ Repo, b *Draft) error {
	rr, err := s.q.GetReviewRequest(ctx, *run.ReviewRequestID)
	if err != nil {
		return err
	}
	b.Title = rr.Title
	b.Vars["Title"], b.Vars["Description"], b.Vars["Base"], b.Vars["Head"] = rr.Title, rr.Description, rr.Base, rr.Head
	// The repositories that call or use this one, which QA may read (D89, D91).
	if b.Vars["Neighbours"], err = s.ReadsText(ctx, run.ID); err != nil {
		return err
	}
	if run.PartID != nil {
		b.Prompt, err = s.partBriefing(ctx, run, b.Vars)
	}
	return err
}

// reviewAgain reviews the run's review request again.
func (s *Service) reviewAgain(ctx context.Context, by core.User, run Run) (RetryResult, error) {
	_, err := s.ReviewAgain(ctx, by, *run.ReviewRequestID)
	return RetryResult{Note: "The review is being planned; its run shows on the review's page."}, err
}

// RetryReviews starts the reviews again whose newest run failed, as r allows (D86). Parts of a
// large review are retried within their case. It returns how many it started.
func (s *Service) RetryReviews(ctx context.Context, r Retry) (int, error) {
	if !s.RoleOn(RoleQA) || r.Times <= 0 {
		return 0, nil
	}
	started := 0
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		reviews, err := q.ReviewsToRetry(ctx, dbq.ReviewsToRetryParams{RetryAfter: dbq.Interval(r.After), Retries: int32(r.Times)})
		if err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		for _, rv := range reviews {
			if err := core.WriteAudit(ctx, q, RetryActor, "review_request.retry", rv.ReviewRequestID.String(),
				map[string]any{"retry": rv.Failures, "of": r.Times}); err != nil {
				return err
			}
			if err := s.queue.EnqueueReviewStart(ctx, tx, rv.ReviewRequestID, rv.UserID, now); err != nil {
				return err
			}
			started++
		}
		return nil
	})
	return started, err
}

// ReviewRequestRuns lists all of a review request's runs, its split's parts included, newest first.
func (s *Service) ReviewRequestRuns(ctx context.Context, id uuid.UUID) ([]Run, error) {
	rows, err := s.q.AllRunsForReviewRequest(ctx, &id)
	out := make([]Run, len(rows))
	for i, r := range rows {
		out[i] = RunFrom(r)
	}
	return out, err
}
