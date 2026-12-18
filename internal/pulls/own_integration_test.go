package pulls_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/engineer"
	"zunft/internal/enum"
)

// Where a person opens the pull requests (D124): Zunft pushes the branch, a person opens the pull
// request from it, and GitHub's event makes it the task's own, with its author. QA reviewed the
// change before the ack and doesn't review it a second time; once someone else pushes onto the
// branch, it isn't that change any more. A fork's branch of the same name is a stranger's.
func TestPersonOpensZunftsPullRequest(t *testing.T) {
	e := setup(t)
	e.outbox.WithGitHub(e.app, "https://zunft.example.com", false)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Show cents"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	cs := e.engineer(t, run, wi, "cents.go")
	if _, err := e.pool.Exec(ctx, `INSERT INTO reviews (change_set_id, verdict, summary) VALUES ($1, 'approve', 'Fine.')`, cs.ID); err != nil {
		t.Fatal(err)
	}
	if res := e.push(t, cs); !strings.Contains(res, "waits for a person to open the pull request") {
		t.Fatalf("push: %s", res)
	}
	if n := len(e.gh.Pulls("example-org", "payments-api")); n != 0 {
		t.Fatalf("Zunft opened %d pull requests", n)
	}

	// A branch of the same name in a fork isn't the task's.
	if _, err := e.gh.OpenForkPull("example-org", "payments-api", cs.Branch, "main", "Show cents", "", "mallory"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if w, err := e.runs.Engineer.WorkItem(ctx, wi.ID); err != nil || w.PullRequest != nil {
		t.Fatalf("a fork's pull request became the task's: %+v, %v", w.PullRequest, err)
	}
	if len(e.q.reviews) != 1 {
		t.Fatalf("a stranger's pull request is reviewed like any: %v", e.q.reviews)
	}

	// Lena opens it from Zunft's branch: the task's pull request, hers, and no second review.
	if _, err := e.gh.OpenPull("example-org", "payments-api", cs.Branch, "main", "Show cents", "", "lena", false); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	w, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || w.PullRequest == nil || w.PullRequest.Number != 2 || w.PullRequest.Author != "lena" || w.PullRequest.HeadSHA != cs.HeadSHA {
		t.Fatalf("the task's pull request: %+v, %v", w.PullRequest, err)
	}
	if len(e.q.reviews) != 1 {
		t.Fatalf("QA reviews the change it reviewed before the ack again: %v", e.q.reviews)
	}

	// CI's verdict on it reaches the task as on a pull request Zunft opened.
	if err := e.gh.FinishChecks("example-org", "payments-api", cs.HeadSHA, map[string]string{"test": ""}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	if w, _ = e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest.Checks == nil || w.PullRequest.Checks.Status != enum.CheckPassed {
		t.Fatalf("checks: %+v", w.PullRequest.Checks)
	}

	// Someone pushes onto the branch: not the change QA saw, so QA reviews the pull request
	// (D146). The stranger's pull request of the same branch name is reviewed again too.
	stranger := e.q.reviews[0]
	if _, err := e.gh.Commit("example-org", "payments-api", cs.Branch, "", map[string]string{"README.md": "x\n"}, "Readme"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	var own []uuid.UUID
	for _, id := range e.q.reviews {
		if id != stranger {
			own = append(own, id)
		}
	}
	if len(own) != 1 {
		t.Fatalf("a pull request with someone else's commits isn't reviewed: %v", e.q.reviews)
	}
	if rr, err := e.runs.QA.ReviewRequest(ctx, own[0]); err != nil || rr.PullRequest == nil || rr.PullRequest.Number != 2 {
		t.Fatalf("the review is of %+v, %v; want the task's pull request", rr.PullRequest, err)
	}
}
