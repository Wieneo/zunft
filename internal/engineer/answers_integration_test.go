package engineer_test

import (
	"strings"
	"testing"

	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// The Engineer asks instead of guessing; its commits are kept, and an engineer's answer starts a
// run that continues the task from them, told the question and the answer.
func TestAnswerQuestion(t *testing.T) {
	e := setup(t, 1_000_000)
	run := e.EngineerRun(t, "Remove the old endpoint")
	cs, err := e.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{
		Summary:  "Found two callers of /v1/stats; moved one to /v2.",
		Question: "The billing job still calls /v1/stats. Remove it anyway, or keep it deprecated?",
	})
	if err != nil || cs.Status != enum.ChangeSetQuestion {
		t.Fatalf("submit = %+v, %v", cs, err)
	}
	// The runner uploads the commits made before asking; they're kept, not checked.
	sha := strings.Repeat("a", 40)
	if cs, err = e.Engineer.UploadChangeSet(t.Context(), run, engineer.Upload{Branch: e.branchOf(t, run), BaseSHA: sha, HeadSHA: strings.Repeat("b", 40), Bundle: []byte("bundle")}); err != nil || cs.Status != enum.ChangeSetQuestion || cs.BundleSize != 6 {
		t.Fatalf("upload = %+v, %v", cs, err)
	}
	if len(e.Queue.Checks) != 0 {
		t.Errorf("a question's commits were checked: %v", e.Queue.Checks)
	}
	if _, err := e.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}

	open, err := e.Engineer.OpenQuestions(t.Context())
	if err != nil || len(open) != 1 || open[0].ChangeSetID != cs.ID || open[0].Title != "Remove the old endpoint" || open[0].Repo != "demo" || !open[0].Commits {
		t.Fatalf("open questions = %+v, %v", open, err)
	}
	if n, _ := e.Engineer.CountOpenQuestions(t.Context()); n != 1 {
		t.Errorf("count = %d", n)
	}
	if _, err := e.Engineer.AnswerQuestion(t.Context(), e.User, cs.ID, "  "); err == nil {
		t.Error("an empty answer passed")
	}

	next, err := e.Engineer.AnswerQuestion(t.Context(), e.User, cs.ID, "Keep it, deprecated, and log each call.")
	if err != nil || next.ContinuesRunID == nil || *next.ContinuesRunID != run.ID || next.Status != enum.RunQueued || next.Reason != enum.RunAnswer {
		t.Fatalf("answer = %+v, %v", next, err)
	}
	if _, err := e.Engineer.AnswerQuestion(t.Context(), e.User, cs.ID, "Again"); err == nil {
		t.Error("answered twice")
	}
	if open, _ := e.Engineer.OpenQuestions(t.Context()); len(open) != 0 {
		t.Errorf("still open: %+v", open)
	}
	got, err := e.Engineer.ChangeSet(t.Context(), cs.ID)
	if err != nil || got.Status != enum.ChangeSetContinued || got.Answer != "Keep it, deprecated, and log each call." || got.AnsweredBy != "Lena Hoffmann" || got.AnsweredAt == nil {
		t.Errorf("answered change set = %+v, %v", got, err)
	}

	// The continuing run starts from the asking run's commits, told the question and the answer.
	next, _, err = e.Runs.Start(t.Context(), next.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Continue || b.Base != sha {
		t.Errorf("briefing: continue %v, base %s", b.Continue, b.Base)
	}
	for _, want := range []string{"Where the previous run left off", "Remove it anyway, or keep it deprecated?", "Lena Hoffmann answered:", "Keep it, deprecated, and log each call.", "Its commits are on the branch already.", "moved one to /v2"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// A question goes stale once another run took the task on: it's no longer open, and answering it
// is refused.
func TestStaleQuestion(t *testing.T) {
	e := setup(t, 1_000_000)
	run := e.EngineerRun(t, "Something unclear")
	cs, err := e.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Unclear.", Question: "Which one?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Engineer.StartEngineer(t.Context(), e.User, *run.WorkItemID); err != nil {
		t.Fatal(err)
	}
	if open, _ := e.Engineer.OpenQuestions(t.Context()); len(open) != 0 {
		t.Errorf("open after a new run: %+v", open)
	}
	if _, err := e.Engineer.AnswerQuestion(t.Context(), e.User, cs.ID, "This one."); err == nil {
		t.Error("answered a stale question")
	}
}

// branchOf is the branch an Engineer run commits on.
func (e *env) branchOf(t *testing.T, run runs.Run) string {
	t.Helper()
	b, err := e.Runs.Briefing(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return b.Branch
}
