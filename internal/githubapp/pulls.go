package githubapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
)

// PullRequest is a pull request on GitHub, as far as Zunft needs it.
type PullRequest struct {
	Number  int
	URL     string
	Title   string
	Head    string
	Base    string
	HeadSHA string
	State   string // open, closed
	Merged  bool
	Draft   bool
	Author  string
}

func pullFrom(p *github.PullRequest) PullRequest {
	return PullRequest{
		Number: p.GetNumber(), URL: p.GetHTMLURL(), Title: p.GetTitle(), Head: p.GetHead().GetRef(), Base: p.GetBase().GetRef(),
		HeadSHA: p.GetHead().GetSHA(), State: p.GetState(), Merged: p.GetMerged(), Draft: p.GetDraft(), Author: p.GetUser().GetLogin(),
	}
}

// OpenFrom is the open pull request from a branch of the repository, nil if there's none; read
// with a read-only token.
func (a *App) OpenFrom(ctx context.Context, r Repo, head string) (*PullRequest, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return nil, err
	}
	open, _, err := gh.PullRequests.List(ctx, r.Owner, r.Name, &github.PullRequestListOptions{State: "open", Head: r.Owner + ":" + head})
	if err != nil {
		return nil, fmt.Errorf("listing pull requests: %w", err)
	}
	if len(open) == 0 {
		return nil, nil
	}
	p := pullFrom(open[0])
	return &p, nil
}

// OpenDraft opens a draft pull request from head into base, or returns the open one from head;
// created says which. Only the outbox calls it, after an ack.
func (a *App) OpenDraft(ctx context.Context, r Repo, head, base, title, body string) (PullRequest, bool, error) {
	open, err := a.OpenFrom(ctx, r, head)
	if err != nil {
		return PullRequest{}, false, err
	}
	if open != nil {
		return *open, false, nil
	}
	gh, err := a.Client(ctx, r, true)
	if err != nil {
		return PullRequest{}, false, err
	}
	p, _, err := gh.PullRequests.Create(ctx, r.Owner, r.Name, github.CreatePullRequest{
		Title: new(title), Head: head, Base: base, Body: new(body), Draft: new(true),
	})
	if err != nil {
		return PullRequest{}, false, fmt.Errorf("opening a pull request: %w", err)
	}
	return pullFrom(p), true, nil
}

// MaxPullURL is how long the address of GitHub's form may get: well under what its servers take
// in a request line (they answer 414 beyond some 8000 bytes).
const MaxPullURL = 6000

// NewPullURL is where a person opens a pull request from head into base on GitHub: the compare
// page with its form open and filled in with a title and a body, both of which they can still
// change. Whoever calls it keeps the body short enough for MaxPullURL.
func (a *App) NewPullURL(r Repo, head, base, title, body string) string {
	return fmt.Sprintf("%s/%s/%s/compare/%s...%s?", a.server.String(), url.PathEscape(r.Owner), url.PathEscape(r.Name), refPath(base), refPath(head)) +
		url.Values{"quick_pull": {"1"}, "title": {title}, "body": {body}}.Encode()
}

// refPath is a branch name in a path: its slashes stay.
func refPath(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// Comment posts a comment on a pull request and returns its id. The outbox calls it after an
// ack; the checks and conflicts looks call it when they start a fix, to say Zunft saw what's
// wrong (D97, D133).
func (a *App) Comment(ctx context.Context, r Repo, number int, body string) (int64, error) {
	gh, err := a.Client(ctx, r, true)
	if err != nil {
		return 0, err
	}
	c, _, err := gh.Issues.CreateComment(ctx, r.Owner, r.Name, number, github.IssueCommentRequest{Body: body})
	if err != nil {
		return 0, err
	}
	return c.GetID(), nil
}

// EditComment rewrites a comment Zunft posted on a pull request: the checks and conflicts looks
// keep one comment per pull request and update it, so a new failure or a new conflict never adds
// one (D97, D133).
func (a *App) EditComment(ctx context.Context, r Repo, id int64, body string) error {
	gh, err := a.Client(ctx, r, true)
	if err != nil {
		return err
	}
	_, _, err = gh.Issues.UpdateComment(ctx, r.Owner, r.Name, id, github.IssueCommentRequest{Body: body})
	return err
}

// DeleteComment takes a comment Zunft posted on a pull request away: the comment that tells
// people of a rewritten review is replaced by the next one, so a pull request carries one
// (D148). A comment that is gone already is no error.
func (a *App) DeleteComment(ctx context.Context, r Repo, id int64) error {
	gh, err := a.Client(ctx, r, true)
	if err != nil {
		return err
	}
	if _, err = gh.Issues.DeleteComment(ctx, r.Owner, r.Name, id); NotFound(err) {
		return nil
	}
	return err
}

// Pull reads a pull request, with a read-only token.
func (a *App) Pull(ctx context.Context, r Repo, number int) (PullRequest, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return PullRequest{}, err
	}
	p, _, err := gh.PullRequests.Get(ctx, r.Owner, r.Name, number)
	if err != nil {
		return PullRequest{}, err
	}
	return pullFrom(p), nil
}

// DiffLines are the lines of each file a review may comment on: the new side of the pull
// request's diff, added and unchanged lines in its hunks. GitHub refuses comments elsewhere.
func (a *App) DiffLines(ctx context.Context, r Repo, number int) (map[string]map[int]bool, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return nil, err
	}
	out := map[string]map[int]bool{}
	opt := &github.ListOptions{PerPage: 100}
	for page := 0; page < 30; page++ { // GitHub lists at most 3000 files
		files, res, err := gh.PullRequests.ListFiles(ctx, r.Owner, r.Name, number, opt)
		if err != nil {
			return nil, fmt.Errorf("listing the pull request's files: %w", err)
		}
		for _, f := range files {
			out[f.GetFilename()] = PatchLines(f.GetPatch())
		}
		if res.NextPage == 0 {
			break
		}
		opt.Page = res.NextPage
	}
	return out, nil
}

// PatchLines are the new side's line numbers in a patch's hunks.
func PatchLines(patch string) map[int]bool {
	lines := map[int]bool{}
	n := 0
	for _, l := range strings.Split(patch, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			// @@ -a,b +c,d @@: the new side starts at line c.
			n = 0
			if i := strings.Index(l, " +"); i >= 0 {
				rest := l[i+2:]
				if j := strings.IndexAny(rest, ", "); j >= 0 {
					rest = rest[:j]
				}
				n, _ = strconv.Atoi(rest)
			}
		case n == 0:
		case strings.HasPrefix(l, "-"), strings.HasPrefix(l, `\`):
		default: // added, or unchanged context
			lines[n] = true
			n++
		}
	}
	return lines
}

// ReviewComment is a comment on one line of the new side of a pull request.
type ReviewComment struct {
	Path string
	Line int
	Body string
}

// CreateReview posts a review that only comments: it never approves or asks for changes, so
// only people count for branch protection. commit is the commit reviewed. It returns the
// review's id, which EditReview takes, and its page. Only the outbox calls it.
func (a *App) CreateReview(ctx context.Context, r Repo, number int, commit, body string, comments []ReviewComment) (int64, string, error) {
	gh, err := a.Client(ctx, r, true)
	if err != nil {
		return 0, "", err
	}
	req := &github.PullRequestReviewRequest{Body: new(body), Event: new("COMMENT")}
	if commit != "" {
		req.CommitID = new(commit)
	}
	for _, c := range comments {
		req.Comments = append(req.Comments, &github.DraftReviewComment{
			Path: new(c.Path), Line: new(c.Line), Side: new("RIGHT"), Body: new(c.Body),
		})
	}
	rv, _, err := gh.PullRequests.CreateReview(ctx, r.Owner, r.Name, number, req)
	if err != nil {
		return 0, "", err
	}
	return rv.GetID(), rv.GetHTMLURL(), nil
}

// EditReview rewrites the text of a review Zunft posted: QA's review of a pull request is kept
// current in place, so new commits never add another one (D146). The comments the review made
// on lines stay as they are; GitHub marks those whose lines changed as outdated.
func (a *App) EditReview(ctx context.Context, r Repo, number int, id int64, body string) error {
	gh, err := a.Client(ctx, r, true)
	if err != nil {
		return err
	}
	_, _, err = gh.PullRequests.UpdateReview(ctx, r.Owner, r.Name, number, id, body)
	return err
}

// Unprocessable says GitHub refused a request's content (422), e.g. a review comment on a line
// that isn't in the diff any more.
func Unprocessable(err error) bool {
	var e *github.ErrorResponse
	return errors.As(err, &e) && e.Response != nil && e.Response.StatusCode == http.StatusUnprocessableEntity
}

// NotFound says GitHub has no such thing (any more).
func NotFound(err error) bool {
	var e *github.ErrorResponse
	return errors.As(err, &e) && e.Response != nil && e.Response.StatusCode == http.StatusNotFound
}

// CheckRun is a check on a commit, as far as Zunft needs it. GitHub has two kinds: check runs,
// which GitHub Actions and other Apps report, and commit statuses, which CI systems outside
// GitHub report (Jenkins, Prow and others). Reported marks a commit status: it says only its
// state, a line of description and a link, and it has no log Zunft could read.
type CheckRun struct {
	ID         int64
	Name       string // a commit status's context
	Status     string // queued, in_progress, completed; a pending commit status is in_progress
	Conclusion string // success, failure, timed_out, cancelled, neutral, skipped, …; a commit status's state: success, failure, error
	URL        string
	App        string // the app that runs it, e.g. github-actions
	Summary    string // a commit status's description
	Text       string
	Reported   bool
}

// Failed says whether a completed check failed: cancelled, skipped and neutral ones didn't. A
// commit status in the state error did: its check couldn't run.
func (c CheckRun) Failed() bool {
	return c.Conclusion == "failure" || c.Conclusion == "timed_out" || c.Conclusion == "startup_failure" || c.Conclusion == "error"
}

// Checks lists what checks a commit on GitHub: the latest run of each check run, then the latest
// of each commit status (D126).
func (a *App) Checks(ctx context.Context, r Repo, sha string) ([]CheckRun, error) {
	runs, err := a.CheckRuns(ctx, r, sha)
	if err != nil {
		return nil, err
	}
	statuses, err := a.Statuses(ctx, r, sha)
	if err != nil {
		return nil, err
	}
	return append(runs, statuses...), nil
}

// Statuses lists the latest commit status of each context on a commit, with a read-only token.
func (a *App) Statuses(ctx context.Context, r Repo, sha string) ([]CheckRun, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return nil, err
	}
	var out []CheckRun
	opt := &github.ListOptions{PerPage: 100}
	for page := 0; page < 10; page++ {
		res, resp, err := gh.Repositories.GetCombinedStatus(ctx, r.Owner, r.Name, sha, opt)
		if err != nil {
			return nil, fmt.Errorf("listing the commit statuses: %w", err)
		}
		for _, st := range res.Statuses {
			c := CheckRun{ID: st.GetID(), Name: st.GetContext(), Status: "in_progress", URL: st.GetTargetURL(), Summary: st.GetDescription(), Reported: true}
			if state := st.GetState(); state != "pending" {
				c.Status, c.Conclusion = "completed", state
			}
			out = append(out, c)
		}
		if resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}
	return out, nil
}

// CheckRuns lists the latest check run of each check on a commit, with a read-only token.
func (a *App) CheckRuns(ctx context.Context, r Repo, sha string) ([]CheckRun, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return nil, err
	}
	var out []CheckRun
	opt := &github.ListCheckRunsOptions{Filter: new("latest"), ListOptions: github.ListOptions{PerPage: 100}}
	for page := 0; page < 10; page++ {
		res, resp, err := gh.Checks.ListCheckRunsForRef(ctx, r.Owner, r.Name, sha, opt)
		if err != nil {
			return nil, fmt.Errorf("listing the checks: %w", err)
		}
		for _, c := range res.CheckRuns {
			out = append(out, CheckRun{
				ID: c.GetID(), Name: c.GetName(), Status: c.GetStatus(), Conclusion: c.GetConclusion(), URL: c.GetDetailsURL(),
				App: c.GetApp().GetSlug(), Summary: c.GetOutput().GetSummary(), Text: c.GetOutput().GetText(),
			})
		}
		if resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}
	return out, nil
}

// JobLog is the end of a GitHub Actions job's log, at most limit bytes, without timestamps and
// colours. A check run from Actions has its job's ID.
func (a *App) JobLog(ctx context.Context, r Repo, jobID int64, limit int) (string, error) {
	gh, err := a.Client(ctx, r, false)
	if err != nil {
		return "", err
	}
	u, _, err := gh.Actions.GetWorkflowJobLogs(ctx, r.Owner, r.Name, jobID, 3)
	if err != nil {
		return "", fmt.Errorf("the job's log: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	res, err := a.http.Do(req) // a signed address: no token
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the job's log: %s", res.Status)
	}
	// Logs can be long: keep the last 4 MB read, then the end of that.
	var buf []byte
	chunk := make([]byte, 64<<10)
	for {
		n, err := res.Body.Read(chunk)
		buf = append(buf, chunk[:n]...)
		if len(buf) > 4<<20 {
			buf = buf[len(buf)-(4<<20):]
		}
		if err != nil {
			break
		}
	}
	return LogTail(string(buf), limit), nil
}

var (
	logStamp = regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z ?`)
	logColor = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")
)

// LogTail is the end of a log, at most limit bytes from whole lines, without timestamps and
// colours.
func LogTail(log string, limit int) string {
	log = logColor.ReplaceAllString(logStamp.ReplaceAllString(log, ""), "")
	log = strings.TrimRight(log, "\n")
	if len(log) <= limit {
		return log
	}
	log = log[len(log)-limit:]
	if i := strings.IndexByte(log, '\n'); i >= 0 {
		log = log[i+1:]
	}
	return "…\n" + log
}
