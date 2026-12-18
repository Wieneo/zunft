package pulls_test

import (
	"strings"
	"testing"

	"zunft/internal/db/dbq"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/repocache"
)

// When the default branch moves and the task's branch can't merge any more, the conflicts sweep
// notes the files that get in the way and starts the Engineer rebasing the branch onto the
// current default branch (D133). A rebase starts only for a head Zunft pushed itself.
func TestConflictsStartRebaseOnZunftsPullRequest(t *testing.T) {
	e := setup(t)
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
	if res := e.push(t, cs); !strings.Contains(res, "Opened draft pull request #1") {
		t.Fatalf("push: %s", res)
	}
	e.q.handled(t, e.svc) // the pull request's own events

	// The branch merges into main as it is.
	e.cacheSync(t)
	if err := e.svc.Conflicts(ctx); err != nil {
		t.Fatal(err)
	}
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); w.PullRequest != nil && len(w.PullRequest.Conflicts) != 0 {
		t.Fatalf("a clean merge flagged: %+v", w.PullRequest)
	}

	// Main moves and adds the same file the branch added: the branch can't merge any more.
	newHead, err := e.gh.Commit("example-org", "payments-api", "main", "", map[string]string{
		"cents.go": "package main\n\nexport const cents = 0\n",
	}, "Move cents")
	if err != nil {
		t.Fatal(err)
	}
	e.cacheSync(t)
	if err := e.svc.Conflicts(ctx); err != nil {
		t.Fatal(err)
	}
	w, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || w.PullRequest == nil {
		t.Fatalf("the task's pull request: %+v, %v", w.PullRequest, err)
	}
	if got := strings.Join(w.PullRequest.Conflicts, ", "); got != "cents.go" {
		t.Fatalf("conflicts: %q, want cents.go", got)
	}
	row, err := dbq.New(e.pool).LatestPullRequestConflict(ctx, w.PullRequest.ID)
	if err != nil || !row.Conflicts || row.RunID == nil {
		t.Fatalf("the conflict's rebase: %+v, %v", row, err)
	}

	// The rebase run starts from the current default branch, with the branch's old head, and knows
	// what got in the way.
	fix, err := e.runs.Runs.Run(ctx, *row.RunID)
	if err != nil || fix.Role != "engineer" || fix.WorkItemID == nil || *fix.WorkItemID != wi.ID {
		t.Fatalf("the rebase run: %+v, %v", fix, err)
	}
	b, err := e.runs.Runs.Briefing(ctx, fix)
	if err != nil {
		t.Fatal(err)
	}
	if b.Rebase != cs.HeadSHA || b.Base != newHead || b.Branch != cs.Branch {
		t.Fatalf("briefing: rebase %s, base %s (want %s), branch %s", b.Rebase, b.Base, newHead, b.Branch)
	}
	for _, want := range []string{"## The merge conflict", "pull request #1", "cents.go"} {
		if !strings.Contains(b.Prompt, want) {
			t.Fatalf("the briefing lacks %q:\n%s", want, b.Prompt)
		}
	}
	if w.PullRequest.ConflictRun == nil || *w.PullRequest.ConflictRun != fix.ID || fix.Reason != enum.RunConflict {
		t.Fatalf("the task's pull request names its rebase: %+v, the run's reason is %q", w.PullRequest.ConflictRun, fix.Reason)
	}

	// The pull request is told on GitHub that Zunft saw the conflict and is rebasing it.
	comments := e.gh.Pull("example-org", "payments-api", 1).Comments
	if len(comments) != 1 || !strings.Contains(comments[0].Body, "can no longer be merged") ||
		!strings.Contains(comments[0].Body, "cents.go") || !strings.Contains(comments[0].Body, "rebasing") {
		t.Fatalf("the pull request's comments: %+v", comments)
	}

	// Someone else pushes to the branch: the next look starts no rebase over their commits.
	other, err := e.gh.Commit("example-org", "payments-api", cs.Branch, "", map[string]string{"notes.md": "mine\n"}, "Notes")
	if err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc) // the branch's new commit on the pull request
	e.cacheSync(t)
	if err := e.svc.Conflicts(ctx); err != nil {
		t.Fatal(err)
	}
	row, err = dbq.New(e.pool).LatestPullRequestConflict(ctx, w.PullRequest.ID)
	if err != nil || row.HeadSha != other || !row.Conflicts || row.RunID != nil {
		t.Fatalf("over someone else's push: %+v, %v", row, err)
	}
	if got := e.gh.Pull("example-org", "payments-api", 1).Comments; len(got) != 1 {
		t.Fatalf("the notice gained a comment: %+v", got)
	}
}

// cacheSync fetches the repository into the conflicts sweep's cache, as its next minute's look
// would.
func (e *env) cacheSync(t *testing.T) {
	t.Helper()
	if _, err := e.cache.Sync(t.Context(), repocache.Repo{ID: e.repo.ID, Remote: e.repo.Remote, DefaultBranch: e.repo.DefaultBranch}); err != nil {
		t.Fatal(err)
	}
}
