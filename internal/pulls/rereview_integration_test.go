package pulls_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/enum"
	"zunft/internal/outbox"
	"zunft/internal/qa"
)

const reviewOwner, reviewRepo, reviewBranch = "example-org", "payments-api", "lena/rounding"

// theirPull is a person's pull request, open and ready, which QA was started on. It returns the
// review request and the pull request's head.
func (e *env) theirPull(t *testing.T) (uuid.UUID, string) {
	t.Helper()
	if _, err := e.gh.Commit(reviewOwner, reviewRepo, reviewBranch, "refs/heads/main", map[string]string{
		"amount.go": "package main\n\nfunc Format(c int64) string {\n\treturn fmt.Sprint(c / 100)\n}\n",
	}, "Format euros"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gh.OpenPull(reviewOwner, reviewRepo, reviewBranch, "main", "Format euros", "Shows amounts in euros.", "lena", false); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if len(e.q.reviews) != 1 {
		t.Fatalf("the pull request's review: %v", e.q.reviews)
	}
	return e.q.reviews[0], e.gh.Pull(reviewOwner, reviewRepo, 1).HeadSHA
}

// theyPush is a new commit on the person's pull request, which Zunft hears of.
func (e *env) theyPush(t *testing.T, file string) string {
	t.Helper()
	sha, err := e.gh.Commit(reviewOwner, reviewRepo, reviewBranch, "", map[string]string{file: "package main\n"}, "Add "+file)
	if err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	return sha
}

// qaStarts has the review the worker would plan start as one run, and returns it running.
func (e *env) qaStarts(t *testing.T, rrID uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	// As the worker does: nothing starts if a review started since this one was asked for.
	var asked time.Time
	if err := e.pool.QueryRow(ctx, `SELECT now()`).Scan(&asked); err != nil {
		t.Fatal(err)
	}
	if err := e.runs.QA.StartReview(ctx, rrID, uuid.Nil, asked, nil); err != nil {
		t.Fatal(err)
	}
	rr, err := e.runs.QA.ReviewRequest(ctx, rrID)
	if err != nil || rr.LatestRun == nil {
		t.Fatalf("the review's run: %+v, %v", rr.LatestRun, err)
	}
	if _, _, err := e.runs.Runs.Start(ctx, rr.LatestRun.ID); err != nil {
		t.Fatal(err)
	}
	return rr.LatestRun.ID
}

// qaHandsIn has a running review hand in its result, with one comment, and what the worker does
// then: the review is proposed for posting. nil when it isn't.
func (e *env) qaHandsIn(t *testing.T, rrID, runID uuid.UUID, summary string) *outbox.Item {
	t.Helper()
	return e.qaFinds(t, rrID, runID, qa.ReviewInput{
		Verdict: "comment", Summary: summary,
		Comments: []qa.Comment{{Path: "amount.go", Line: 4, Severity: "major", Body: "The cents are lost."}},
	})
}

// qaFinds is qaHandsIn with the review QA hands in.
func (e *env) qaFinds(t *testing.T, rrID, runID uuid.UUID, in qa.ReviewInput) *outbox.Item {
	t.Helper()
	ctx := t.Context()
	run, err := e.runs.Runs.Run(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.QA.SubmitReview(ctx, run, in); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, runID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ProposeReview(ctx, rrID)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// posted is a person's pull request whose first review an engineer acked, so that it is on
// GitHub.
func (e *env) posted(t *testing.T) (uuid.UUID, string) {
	t.Helper()
	ctx := t.Context()
	rrID, head := e.theirPull(t)
	it := e.qaHandsIn(t, rrID, e.qaStarts(t, rrID), "Formats euros but drops the cents.")
	if it == nil || it.Status != enum.OutboxPending || it.WithoutAck {
		t.Fatalf("the first review waits for an ack: %+v", it)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	return rrID, head
}

// onGitHub is the one review Zunft has on the person's pull request.
func (e *env) onGitHub(t *testing.T) string {
	t.Helper()
	p := e.gh.Pull(reviewOwner, reviewRepo, 1)
	if len(p.Reviews) != 1 {
		t.Fatalf("%d reviews on the pull request, want Zunft's one: %+v", len(p.Reviews), p.Reviews)
	}
	if len(p.Reviews[0].Comments) != 1 {
		t.Fatalf("the first review's comments on lines: %+v", p.Reviews[0].Comments)
	}
	return p.Reviews[0].Body
}

func has(t *testing.T, text string, want []string, not ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("the review lacks %q:\n%s", w, text)
		}
	}
	for _, n := range not {
		if strings.Contains(text, n) {
			t.Errorf("the review says %q:\n%s", n, text)
		}
	}
}

// After an engineer acked the first review of a pull request, Zunft keeps it current (D146):
// new commits start QA on its own, the review on GitHub says so meanwhile, and the new review
// replaces it in place without another ack.
func TestNewCommitsAreReviewedAndTheReviewIsRewritten(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	rrID, first := e.posted(t)
	has(t, e.onGitHub(t), []string{"### 💬 Zunft's QA review: comments", "<sub>Of `" + first[:8] + "`.</sub>", "drops the cents", "Lena Hoffmann approved posting it in Zunft"}, "is reviewing")
	// GitHub notifies people of the review itself: no comment beside it.
	if said := e.gh.Pull(reviewOwner, reviewRepo, 1).Comments; len(said) != 0 {
		t.Fatalf("a comment beside the first review: %+v", said)
	}

	second := e.theyPush(t, "cents.go")
	if len(e.q.reviews) != 2 || e.q.reviews[1] != rrID {
		t.Fatalf("the push started no review: %v", e.q.reviews)
	}
	if rr, _ := e.runs.QA.ReviewRequest(ctx, rrID); rr.Head != second {
		t.Fatalf("the review request is at %s, want the new head %s", rr.Head, second)
	}
	has(t, e.onGitHub(t), []string{
		"### 🔍 Zunft's QA is reviewing the new commits", "Now at `" + second[:8] + "`.",
		"<summary>The review of `" + first[:8] + "`</summary>", "drops the cents",
	})

	it := e.qaHandsIn(t, rrID, e.qaStarts(t, rrID), "The cents are shown now.")
	if it == nil || it.Status != enum.OutboxAcked || !it.WithoutAck {
		t.Fatalf("the review of the new commits: %+v", it)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	if done, _ := e.outbox.Get(ctx, it.ID); done.Status != enum.OutboxDone || !strings.Contains(done.Result, "Updated QA's review on pull request #1") {
		t.Fatalf("after posting: %+v", done)
	}
	has(t, e.onGitHub(t), []string{
		"### 💬 Zunft's QA review: comments", "<sub>Of `" + second[:8] + "`.</sub>", "The cents are shown now.",
		"**Comments**", "/blob/" + second + "/amount.go#L4) **major:** The cents are lost.",
		"Zunft reviewed the new commits on its own and rewrote this review; an engineer acked the first one.",
	}, "is reviewing", "drops the cents", "approved posting it")
	// Nothing is left for the sweep to do.
	if err := e.svc.Reviews(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.q.reviews) != 2 {
		t.Errorf("the sweep started a review of a head that is reviewed: %v", e.q.reviews)
	}
	has(t, e.onGitHub(t), []string{"The cents are shown now."}, "is reviewing")
}

// A review is always of the commit it started at. Commits pushed while it runs don't start a
// second one: its result isn't posted, and the head is reviewed after it.
func TestCommitsPushedDuringAReviewAreReviewedAfterIt(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	rrID, _ := e.posted(t)
	second := e.theyPush(t, "cents.go")
	run := e.qaStarts(t, rrID)
	third := e.theyPush(t, "more.go")
	if len(e.q.reviews) != 2 {
		t.Fatalf("a push started a second review beside the running one: %v", e.q.reviews)
	}
	if rr, _ := e.runs.QA.ReviewRequest(ctx, rrID); rr.Head != second {
		t.Fatalf("the running review's commit changed under it: %s, want %s", rr.Head, second)
	}
	has(t, e.onGitHub(t), []string{"Zunft's QA is reviewing the new commits", "Now at `" + third[:8] + "`."})
	if it := e.qaHandsIn(t, rrID, run, "Of the second commit."); it != nil {
		t.Fatalf("a review of commits that aren't the head any more was proposed: %+v", it)
	}
	// The sweep starts QA on the head.
	if err := e.svc.Reviews(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.q.reviews) != 3 {
		t.Fatalf("the head wasn't reviewed after the running review: %v", e.q.reviews)
	}
	if rr, _ := e.runs.QA.ReviewRequest(ctx, rrID); rr.Head != third {
		t.Fatalf("the review request is at %s, want the head %s", rr.Head, third)
	}
	it := e.qaHandsIn(t, rrID, e.qaStarts(t, rrID), "Of the third commit.")
	if it == nil || !it.WithoutAck {
		t.Fatalf("the review of the head: %+v", it)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	has(t, e.onGitHub(t), []string{"<sub>Of `" + third[:8] + "`.</sub>", "Of the third commit."}, "Of the second commit.", "is reviewing")
}

// A review of the new commits that fails doesn't leave the review on GitHub saying that QA is
// at it: the sweep has it say that there is none, and that QA is at it again when it is.
func TestAReviewOfNewCommitsThatFailsSaysSo(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	rrID, first := e.posted(t)
	second := e.theyPush(t, "cents.go")
	run := e.qaStarts(t, rrID)
	if _, err := e.runs.Runs.Finish(ctx, run, enum.RunFailed, "the model didn't answer"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Reviews(ctx); err != nil {
		t.Fatal(err)
	}
	has(t, e.onGitHub(t), []string{
		"### ⚠️ Zunft's QA couldn't review the new commits", "Now at `" + second[:8] + "`.", "An engineer can start the review again in Zunft.",
		"<summary>The review of `" + first[:8] + "`</summary>", "drops the cents",
	}, "is reviewing")
	// It is started again, as Zunft does itself a few times: the review says so.
	e.qaStarts(t, rrID)
	if err := e.svc.Reviews(ctx); err != nil {
		t.Fatal(err)
	}
	has(t, e.onGitHub(t), []string{"Zunft's QA is reviewing the new commits"}, "couldn't review")
}

// Without an engineer's ack of a first review, nothing is posted on its own: the review of new
// commits waits like the first, which it replaces.
func TestWithoutAFirstAckAReviewOfNewCommitsWaits(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	rrID, _ := e.theirPull(t)
	first := e.qaHandsIn(t, rrID, e.qaStarts(t, rrID), "Formats euros but drops the cents.")
	if first == nil || first.Status != enum.OutboxPending {
		t.Fatalf("the first review: %+v", first)
	}
	e.theyPush(t, "cents.go")
	if len(e.q.reviews) != 2 {
		t.Fatalf("the push started no review: %v", e.q.reviews)
	}
	next := e.qaHandsIn(t, rrID, e.qaStarts(t, rrID), "The cents are shown now.")
	if next == nil || next.Status != enum.OutboxPending || next.WithoutAck {
		t.Fatalf("the review of the new commits: %+v", next)
	}
	if it, _ := e.outbox.Get(ctx, first.ID); it.Status != enum.OutboxSuperseded {
		t.Errorf("the first review's post: %s, want it replaced", it.Status)
	}
	if p := e.gh.Pull(reviewOwner, reviewRepo, 1); len(p.Reviews) != 0 {
		t.Errorf("a review was posted without an ack: %+v", p.Reviews)
	}
}

// GitHub notifies the people on a pull request of a new comment or review, never of an edit. So
// a rewritten review that has something to act on is told in one short comment (D148): the one
// for the commits before is taken away, and a review with nothing to act on leaves none.
func TestARewrittenReviewIsToldInOneComment(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	rrID, _ := e.posted(t)
	// rewrite is a push, QA's review of it, and its post, which needs no ack.
	rewrite := func(file string, in qa.ReviewInput) string {
		t.Helper()
		sha := e.theyPush(t, file)
		it := e.qaFinds(t, rrID, e.qaStarts(t, rrID), in)
		if it == nil || !it.WithoutAck {
			t.Fatalf("the review of %s: %+v", file, it)
		}
		if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	said := func() []string {
		t.Helper()
		var out []string
		for _, c := range e.gh.Pull(reviewOwner, reviewRepo, 1).Comments {
			out = append(out, c.Body)
		}
		return out
	}
	review := fmt.Sprintf("/pull/1#pullrequestreview-%d)", e.gh.Pull(reviewOwner, reviewRepo, 1).Reviews[0].ID)

	second := rewrite("cents.go", qa.ReviewInput{
		Verdict: "request_changes", Summary: "The cents are still lost.", MissingTests: []string{"Format(1050)"},
		Comments: []qa.Comment{{Path: "amount.go", Line: 4, Severity: "blocker", Body: "Integer division."}, {Path: "cents.go", Line: 1, Severity: "nit", Body: "Empty file."}},
	})
	now := said()
	if len(now) != 1 {
		t.Fatalf("after a review with comments: %q", now)
	}
	has(t, now[0], []string{
		"### 🛠️ Zunft's QA reviewed the new commits: changes suggested\n\n", "<sub>Of `" + second[:8] + "`.</sub>",
		"The cents are still lost.", "**2 comments, 1 missing test** in [Zunft's review](", review,
		"GitHub sends no notification for an edit: this comment is the notification.",
	}, "Integer division.")
	has(t, e.onGitHub(t), []string{"Integer division.", "Format(1050)"})

	// The next one replaces it: a pull request carries one.
	third := rewrite("more.go", qa.ReviewInput{
		Verdict: "comment", Summary: "One thing left.",
		Comments: []qa.Comment{{Path: "amount.go", Line: 4, Severity: "major", Body: "Round, don't cut."}},
	})
	if now = said(); len(now) != 1 {
		t.Fatalf("after the next review with comments: %q", now)
	}
	has(t, now[0], []string{"### 💬 Zunft's QA reviewed the new commits: comments", "<sub>Of `" + third[:8] + "`.</sub>", "One thing left.", "**1 comment** in [Zunft's review](", review}, "still lost")

	// Nothing to act on: the review says so, and no comment is left to say otherwise.
	rewrite("done.go", qa.ReviewInput{Verdict: "approve", Summary: "All fine now."})
	if now = said(); len(now) != 0 {
		t.Fatalf("after a review with nothing to act on: %q", now)
	}
	has(t, e.onGitHub(t), []string{"### ✅ Zunft's QA review: looks good", "All fine now."}, "Round, don't cut.")
}
