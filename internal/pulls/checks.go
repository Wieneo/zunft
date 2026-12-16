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
	"zunft/internal/runs"
)

// CI on Zunft's own pull requests (step 5b): when a check finishes on the head of one, the worker
// looks at all of them a minute later; once all are done, it records what failed with the end of
// its log, and the Engineer tries a follow-up fix on top of the commit Zunft pushed. A check is a
// check run (GitHub Actions and other Apps) or a commit status, which CI systems outside GitHub
// report (D126).

// ChecksQueue looks at a pull request's checks soon, once per pull request and commit.
type ChecksQueue interface {
	EnqueuePullChecks(ctx context.Context, pullID uuid.UUID, sha string) error
}

// How much of a failed check's log the Engineer reads.
const logTail = 12000

const (
	// LookAgain is how soon Zunft looks at a commit's checks again while it waits for them.
	LookAgain = 2 * time.Minute
	// LookAgainPending is how soon it looks again while nothing failed and only commit statuses
	// are pending: their events start a look too, so this is for the ones that didn't arrive.
	LookAgainPending = 10 * time.Minute
	// StatusPatience is how long a failure waits for commit statuses that are still pending. A
	// check run ends; a commit status can stay pending for as long as it waits for people (a
	// merge bot's, a licence agreement's), and nothing tells such a one from a job that runs.
	StatusPatience = 10 * time.Minute
)

// checksDone notes that a check finished on a commit: Zunft's pull requests at that commit get
// their checks looked at.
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

// Checks looks at the checks of one of Zunft's pull requests at a commit: its check runs and its
// commit statuses. waited is how long the look has been waiting for them; again says when to
// look once more, 0 for not at all.
//
// Once all are done, it records them, and when some failed on the commit Zunft pushed last,
// starts the Engineer's follow-up fix; when someone else pushed after Zunft, it leaves the
// failure to them. Check runs are always waited for. A commit status that stays pending holds a
// failure back for StatusPatience only, and is named in the record; while nothing failed,
// nothing is recorded as long as one is pending, as on GitHub, where the commit counts as
// pending then (D126).
func (s *Service) Checks(ctx context.Context, pullID uuid.UUID, sha string, waited time.Duration) (again time.Duration, err error) {
	if s.app == nil {
		return 0, nil
	}
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if pr.State != "open" || pr.HeadSha != sha || pr.WorkItemID == nil {
		return 0, nil // moved on
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return 0, err
	}
	r, ok := s.app.Covers(repo.Remote)
	if !ok {
		return 0, nil
	}
	checks, err := s.app.Checks(ctx, r, sha)
	if err != nil || len(checks) == 0 {
		return 0, err
	}
	var pending []string
	failed := false
	for _, c := range checks {
		switch {
		case c.Status == "completed":
			failed = failed || c.Failed()
		case !c.Reported:
			return LookAgain, nil // a check run still runs
		default:
			pending = append(pending, c.Name)
		}
	}
	switch {
	case len(pending) == 0:
	case !failed:
		return LookAgainPending, nil
	case waited < StatusPatience:
		return LookAgain, nil
	}
	var failures []runs.CheckFailure
	for _, c := range checks {
		if !c.Failed() {
			continue
		}
		f := runs.CheckFailure{Name: c.Name, Conclusion: c.Conclusion, URL: c.URL, Summary: clip(strings.TrimSpace(c.Summary+"\n\n"+c.Text), 4000)}
		if c.App == "github-actions" {
			if log, err := s.app.JobLog(ctx, r, c.ID, logTail); err == nil {
				f.Log = log
			} else {
				s.log.Warn("github: a failed job's log", "pull", pr.Number, "check", c.Name, "err", err)
			}
		}
		failures = append(failures, f)
	}
	note := ""
	if len(failures) > 0 {
		last, err := s.q.LastPushedHead(ctx, pr.WorkItemID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
		if last != sha {
			note = "Someone else pushed to the branch after Zunft, so the Engineer leaves the failure to them."
		}
	}
	c, created, err := s.engineer.RecordChecks(ctx, pr.ID, sha, failures, pending, note)
	if err != nil || !created || c.Status == "passed" || note != "" {
		return 0, err
	}
	run, why, err := s.engineer.StartChecksFix(ctx, c.ID)
	if err != nil {
		return 0, err
	}
	if run != nil {
		s.log.Info("github: checks failed, the Engineer tries a fix", "pull", pr.Number, "run", run.ID)
	} else if why != "" {
		s.log.Info("github: checks failed, no fix started", "pull", pr.Number, "why", why)
	}
	return 0, nil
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
