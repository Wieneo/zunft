package pulls

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// CI on Zunft's own pull requests (step 5b): when a check finishes on the head of one, the worker
// looks at all of them a minute later; once all are done, it records what failed with the end of
// its log, and the Engineer tries a follow-up fix on top of the commit Zunft pushed.

// ChecksQueue looks at a pull request's checks soon, once per pull request and commit.
type ChecksQueue interface {
	EnqueuePullChecks(ctx context.Context, pullID uuid.UUID, sha string) error
}

// How much of a failed check's log the Engineer reads.
const logTail = 12000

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

// Checks looks at the checks of one of Zunft's pull requests at a commit. wait: some still run.
// Once all are done, it records them, and when some failed on the commit Zunft pushed last,
// starts the Engineer's follow-up fix; when someone else pushed after Zunft, it leaves the
// failure to them.
func (s *Service) Checks(ctx context.Context, pullID uuid.UUID, sha string) (wait bool, err error) {
	if s.app == nil {
		return false, nil
	}
	pr, err := s.q.GetPullRequest(ctx, pullID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if pr.State != "open" || pr.HeadSha != sha || pr.WorkItemID == nil {
		return false, nil // moved on
	}
	repo, err := s.runs.Repo(ctx, pr.RepoID)
	if err != nil {
		return false, err
	}
	r, ok := s.app.Covers(repo.Remote)
	if !ok {
		return false, nil
	}
	checks, err := s.app.CheckRuns(ctx, r, sha)
	if err != nil || len(checks) == 0 {
		return false, err
	}
	for _, c := range checks {
		if c.Status != "completed" {
			return true, nil
		}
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
			return false, err
		}
		if last != sha {
			note = "Someone else pushed to the branch after Zunft, so the Engineer leaves the failure to them."
		}
	}
	c, created, err := s.engineer.RecordChecks(ctx, pr.ID, sha, failures, note)
	if err != nil || !created || c.Status == "passed" || note != "" {
		return false, err
	}
	run, why, err := s.engineer.StartChecksFix(ctx, c.ID)
	if err != nil {
		return false, err
	}
	if run != nil {
		s.log.Info("github: checks failed, the Engineer tries a fix", "pull", pr.Number, "run", run.ID)
	} else if why != "" {
		s.log.Info("github: checks failed, no fix started", "pull", pr.Number, "why", why)
	}
	return false, nil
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
