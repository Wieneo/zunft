package pulls

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/gfm"
	"zunft/internal/runs"
)

// CI on the pull requests of Zunft's changes (step 5b). A check is a check run (GitHub Actions and
// other Apps) or a commit status, which CI systems outside GitHub report (D126). Zunft looks at
// the checks of a pull request's head commit again and again for as long as it is open, and at
// once when GitHub reports that one finished; what it finds replaces what it knew, so a check
// that is run again and passes, or one that fails late, shows on the task (D127). When checks
// fail on the commit Zunft pushed, the Engineer tries a follow-up fix on top of it.

// ChecksQueue looks at a pull request's checks soon, once per pull request and commit.
type ChecksQueue interface {
	EnqueuePullChecks(ctx context.Context, pullID uuid.UUID, sha string) error
}

// How much of a failed check's log the Engineer reads.
const logTail = 12000

// LookEvery is how often Zunft looks at the checks of an open pull request, by how long they
// have been as they are: often while a commit is fresh, when CI works on it, and seldom on one
// that has waited for a review for days. A finished check that GitHub reports starts a look
// right away, whatever the pace.
func LookEvery(quiet time.Duration) time.Duration {
	switch {
	case quiet < time.Hour:
		return 3 * time.Minute
	case quiet < 24*time.Hour:
		return 15 * time.Minute
	}
	return time.Hour
}

// Look is a pull request whose checks are due for a look, at its head commit.
type Look struct {
	PullID uuid.UUID
	SHA    string
}

// Due lists the open pull requests of tasks whose checks Zunft should look at now.
func (s *Service) Due(ctx context.Context, now time.Time) ([]Look, error) {
	if s.app == nil {
		return nil, nil
	}
	rows, err := s.q.PullRequestsToLookAt(ctx)
	if err != nil {
		return nil, err
	}
	var out []Look
	for _, r := range rows {
		if r.LookedAt == nil || r.ChangedAt == nil || now.Sub(*r.LookedAt) >= LookEvery(now.Sub(*r.ChangedAt)) {
			out = append(out, Look{PullID: r.ID, SHA: r.HeadSha})
		}
	}
	return out, nil
}

// checksDone notes that a check finished on a commit: the pull requests of tasks at that commit
// get their checks looked at.
func (s *Service) checksDone(ctx context.Context, repo *github.Repository, sha string) (string, error) {
	if s.app == nil || s.checks == nil {
		return "no GitHub App", nil
	}
	r, err := s.repoFor(ctx, repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return "not a repository in Zunft", nil
	}
	if err != nil {
		return "", err
	}
	prs, err := s.q.OwnPullRequestsAtHead(ctx, dbq.OwnPullRequestsAtHeadParams{RepoID: r.ID, HeadSha: sha})
	if err != nil {
		return "", err
	}
	if len(prs) == 0 {
		return "not the head of one of Zunft's pull requests", nil
	}
	var nums []string
	for _, pr := range prs {
		if err := s.checks.EnqueuePullChecks(ctx, pr.ID, sha); err != nil {
			return "", err
		}
		nums = append(nums, fmt.Sprintf("#%d", pr.Number))
	}
	return "checks of " + strings.Join(nums, ", ") + " to look at", nil
}

// Checks looks at the checks of a task's pull request at a commit, its check runs and its commit
// statuses, and records what they say now over what Zunft knew (D127):
//
//   - While check runs still run, nothing changes: they end, so Zunft waits for them.
//   - A check failed: failed, with what failed. On the commit Zunft pushed last, the Engineer
//     starts a follow-up fix, once per commit; when someone else pushed after Zunft, the failure
//     is left to them. A check that fails later is added, and a fix that hasn't started yet
//     learns of it.
//   - Nothing failed: pending while commit statuses haven't reported, which are named, else
//     passed. Nothing waits for a pending status: one can stay so for as long as it waits for
//     people. A fix for a failure that is gone is stopped if its run hasn't ended.
func (s *Service) Checks(ctx context.Context, pullID uuid.UUID, sha string) error {
	if s.app == nil {
		return nil
	}
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if pr.State != enum.PullOpen || pr.HeadSha != sha || pr.WorkItemID == nil {
		return nil // moved on
	}
	looked := func(changed bool) error {
		return s.q.MarkChecksLooked(ctx, dbq.MarkChecksLookedParams{PullRequestID: pr.ID, HeadSha: sha, Changed: changed})
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return err
	}
	r, ok := s.app.Covers(repo.Remote)
	if !ok {
		return looked(false)
	}
	checks, err := s.app.Checks(ctx, r, sha)
	if err != nil {
		return err
	}
	if len(checks) == 0 {
		return looked(false)
	}
	var pending []string
	for _, c := range checks {
		switch {
		case c.Status == "completed":
		case !c.Reported:
			return looked(true) // a check run still runs
		default:
			pending = append(pending, c.Name)
		}
	}
	known, err := s.engineer.ChecksAt(ctx, pr.ID, sha)
	if err != nil {
		return err
	}
	var failures []runs.CheckFailure
	for _, c := range checks {
		if !c.Failed() {
			continue
		}
		f := runs.CheckFailure{Name: c.Name, Conclusion: c.Conclusion, URL: c.URL, Summary: clip(strings.TrimSpace(c.Summary+"\n\n"+c.Text), 4000)}
		// A failure Zunft knows already keeps the log it read then: a job that is run again has
		// a new address.
		if was := knownFailure(known, f); was != nil {
			f.Log = was.Log
		} else if c.App == "github-actions" {
			if log, err := s.app.JobLog(ctx, r, c.ID, logTail); err == nil {
				f.Log = log
			} else {
				s.log.Warn("github: a failed job's log", "pull", pr.Number, "check", c.Name, "err", err)
			}
		}
		failures = append(failures, f)
	}
	now, before, err := s.engineer.RecordChecks(ctx, pr.ID, sha, failures, pending)
	if err != nil {
		return err
	}
	changed := before == nil || before.Status != now.Status || before.UpdatedAt != now.UpdatedAt
	if err := looked(changed); err != nil {
		return err
	}
	if before != nil && before.Status == enum.CheckFailed && now.Status != enum.CheckFailed {
		s.log.Info("github: the checks don't fail any more", "pull", pr.Number, "stoppedFix", before.RunID != nil && now.RunID == nil)
		// A notice Zunft posted is edited to say the checks pass, instead of staying stale.
		if pr.CheckNoticeCommentID != 0 {
			s.notice(ctx, pr, noticeChecks, checksGreen(pr, sha))
		}
	} else if now.Status == enum.CheckPassed && (before == nil || before.Status != enum.CheckPassed) && pr.CheckNoticeCommentID != 0 {
		// A later commit passes, such as the fix Zunft pushed: the notice about the failure
		// before it says so, instead of "CI runs on it now" for good.
		s.notice(ctx, pr, noticeChecks, checksGreen(pr, sha))
	} else if before != nil && before.Status != enum.CheckFailed && now.Status == enum.CheckFailed && now.RunID != nil && pr.CheckNoticeCommentID != 0 {
		// It fails again after it was run again, and its fix was made already: the notice
		// doesn't go on saying that the checks pass.
		names := make([]string, len(failures))
		for i, f := range failures {
			names[i] = f.Name
		}
		s.notice(ctx, pr, noticeChecks, checksFailed(pr, sha, names))
	}
	// A failure nobody tried to fix yet, and for which nothing said why not.
	if now.Status != enum.CheckFailed || now.RunID != nil || now.Note != "" {
		return nil
	}
	last, err := s.q.LastPushedHead(ctx, pr.WorkItemID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if last != sha {
		return s.engineer.NoteChecks(ctx, now.ID, "Someone else pushed to the branch after Zunft, so the Engineer leaves the failure to them.")
	}
	run, why, err := s.engineer.StartChecksFix(ctx, now.ID)
	if err != nil {
		return err
	}
	if run != nil {
		s.log.Info("github: checks failed, the Engineer tries a fix", "pull", pr.Number, "run", run.ID)
		// The first notice is a new comment, which GitHub mails: the mark moves from the second.
		s.notice(ctx, pr, noticeChecks, checksNotice(pr, failures, gfm.AtWork("🔧", s.moving(pr.CheckNoticeCommentID != 0))))
	} else if why != "" && changed {
		s.log.Info("github: checks failed, no fix started", "pull", pr.Number, "why", why)
	}
	return nil
}

// knownFailure is the failure Zunft recorded for the same run of a check, nil if it is new.
func knownFailure(known *runs.Checks, f runs.CheckFailure) *runs.CheckFailure {
	if known == nil || known.Status != enum.CheckFailed {
		return nil
	}
	for i, k := range known.Failures {
		if k.Name == f.Name && k.URL == f.URL && k.Conclusion == f.Conclusion && k.Summary == f.Summary {
			return &known.Failures[i]
		}
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}
