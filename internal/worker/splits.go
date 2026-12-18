package worker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"zunft/internal/organizer"
	"zunft/internal/qa"
	"zunft/internal/repocache"
)

// ReviewStartArgs plans and starts a review: one QA run, or a split into parts for a large change
// (work-organizer.md). The worker plans it, because it has the repo cache to count the change.
type ReviewStartArgs struct {
	ReviewRequestID uuid.UUID `json:"reviewRequestId"`
	UserID          uuid.UUID `json:"userId"`
	Since           time.Time `json:"since"`
}

func (ReviewStartArgs) Kind() string { return "review_start" }

func (ReviewStartArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

func (q RunQueue) EnqueueReviewStart(ctx context.Context, tx pgx.Tx, reviewRequestID, userID uuid.UUID, since time.Time) error {
	_, err := q.Client.InsertTx(ctx, tx, ReviewStartArgs{ReviewRequestID: reviewRequestID, UserID: userID, Since: since}, nil)
	return err
}

type reviewStartWorker struct {
	river.WorkerDefaults[ReviewStartArgs]
	qa    *qa.Service
	cache *repocache.Cache
	log   *slog.Logger
}

func (w *reviewStartWorker) Timeout(*river.Job[ReviewStartArgs]) time.Duration {
	return 10 * time.Minute
}

func (w *reviewStartWorker) Work(ctx context.Context, job *river.Job[ReviewStartArgs]) error {
	a := job.Args
	rr, err := w.qa.ReviewRequest(ctx, a.ReviewRequestID)
	if err != nil {
		return err
	}
	// Without a count (no cache, the refs aren't there yet), one run reviews the change, as
	// always; it reports what it can't find.
	var plan *organizer.Plan
	if w.cache != nil {
		dir, err := w.cache.Fresh(ctx, repocache.Repo{ID: rr.Repo.ID, Remote: rr.Repo.Remote, DefaultBranch: rr.Repo.DefaultBranch})
		var files []organizer.ChangedFile
		if err == nil {
			files, err = organizer.Count(ctx, dir, rr.Base, rr.Head)
		}
		if err != nil {
			w.log.Warn("review: couldn't count the change; one run reviews it", "reviewRequest", rr.ID, "err", err)
		} else {
			p, err := organizer.Split(files, w.qa.Limits())
			if errors.Is(err, organizer.ErrTooLarge) {
				return w.qa.RefuseReview(ctx, rr.ID, a.UserID, a.Since, p, sentence(err.Error()))
			}
			w.log.Info("review: planned", "reviewRequest", rr.ID, "files", len(files), "tokens", p.Tokens, "parts", len(p.Parts))
			if len(p.Parts) == 0 && w.qa.ReviewOCR() && p.Tokens > 0 {
				// The OpenCodeReview pass runs beside QA (D134), so a small change is a split
				// of one part, the pass's, and a synthesis that merges both.
				p = wholePlan(p)
			}
			if len(p.Parts) > 0 {
				plan = &p
			}
		}
	}
	return w.qa.StartReview(ctx, rr.ID, a.UserID, a.Since, plan)
}

// sentence makes an error message read as one: capitalised, with a full stop.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	s = string(r)
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// reviewedFiles: a plan's changed files except the skipped ones (lock files, generated code).
func reviewedFiles(p organizer.Plan) []string {
	skip := map[string]bool{}
	for _, s := range p.Skipped {
		skip[s] = true
	}
	var out []string
	for _, f := range p.Files {
		if !skip[f.Path] {
			out = append(out, f.Path)
		}
	}
	return out
}

// wholePlan turns a change that fits one run into a split of one part, because the
// OpenCodeReview pass runs beside QA's part and the synthesis merges both (D134).
func wholePlan(p organizer.Plan) organizer.Plan {
	p.Parts = []organizer.PlanPart{{Title: "the change", Files: reviewedFiles(p), Tokens: p.Tokens}}
	return p
}

// SplitSweepArgs advances every running split: a backstop for runs that ended without the run
// worker advancing their split (cancelled in the UI, past their deadline, a worker that died).
type SplitSweepArgs struct{}

func (SplitSweepArgs) Kind() string { return "split_sweep" }

type splitSweepWorker struct {
	river.WorkerDefaults[SplitSweepArgs]
	qa  *qa.Service
	log *slog.Logger
}

func (w *splitSweepWorker) Work(ctx context.Context, _ *river.Job[SplitSweepArgs]) error {
	ids, err := w.qa.RunningSplits(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := w.qa.AdvanceSplit(ctx, id); err != nil {
			w.log.Warn("split: advance", "split", id, "err", err)
		}
	}
	return nil
}
