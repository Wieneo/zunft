package dependencies_test

import (
	"slices"
	"strings"
	"testing"

	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/enum"
)

// Agents word the command each in their own way, and several runs ask before anyone decided: one
// approval settles the requests it answers. The same command with unchanged files goes through
// with it; another command for the same files isn't run, and its task continues with the approved
// one; changed files and other files stay with a person.
func TestDependenciesOneApprovalSettlesTheVariants(t *testing.T) {
	e := setup(t, 1_000_000)
	q := &depQueue{}
	e.Dependencies.Enable(q)
	first, variant, same, other, changed := e.EngineerRun(t, "One"), e.EngineerRun(t, "Two"), e.EngineerRun(t, "Three"), e.EngineerRun(t, "Four"), e.EngineerRun(t, "Five")

	d := e.ask(t, first, "go mod download", goFiles, unchanged(goFiles), false)
	// Another wording, with one of the files.
	modOnly := goFiles[:1]
	v := e.ask(t, variant, "go mod download all", modOnly, unchanged(modOnly), false)
	s := e.ask(t, same, "go mod download", goFiles, unchanged(goFiles), false)
	npmFiles := []dependencies.DependencyFile{{Path: "package.json", Content: "{}\n"}}
	o := e.ask(t, other, "npm ci", npmFiles, unchanged(npmFiles), false)
	newMod := []dependencies.DependencyFile{{Path: "go.mod", Content: "module demo\n\nrequire example.com/x v1.0.0\n"}}
	c := e.ask(t, changed, "go mod download all", newMod, []dependencies.FileChange{{Path: "go.mod", Change: "changed"}}, false)
	for _, r := range []dependencies.DependencyRequest{d, v, s, o, c} {
		if r.Status != enum.DependencyWaiting {
			t.Fatalf("a new command waits for a person: %+v", r)
		}
	}

	// The decision says what it settles besides its own request.
	waiting, err := e.Dependencies.WaitingDependencyRequests(t.Context())
	if err != nil || len(waiting) != 5 {
		t.Fatalf("waiting = %+v, %v", waiting, err)
	}
	var settles []string
	for _, w := range waiting[0].Settles {
		settles = append(settles, w.Command+": "+string(w.Outcome))
	}
	slices.Sort(settles)
	if want := []string{"go mod download all: replaced", "go mod download: approved"}; waiting[0].ID != d.ID || !slices.Equal(settles, want) {
		t.Fatalf("approving the first settles %q, want %q", settles, want)
	}
	// The narrower request covers no other request's files.
	if got := waiting[1].Settles; waiting[1].ID != v.ID || len(got) != 0 {
		t.Errorf("approving the variant settles %+v", got)
	}

	if _, err := e.Dependencies.DecideDependencies(t.Context(), e.User, d.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	status := func(id dependencies.DependencyRequest) dependencies.DependencyRequest {
		t.Helper()
		r, err := e.Dependencies.DependencyRequest(t.Context(), id.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if v = status(v); v.Status != enum.DependencyReplaced || v.ReplacedBy == nil || *v.ReplacedBy != d.ID || v.DecidedBy == nil || q.fetched(v.ID) {
		t.Errorf("the other wording: %+v", v)
	}
	if s = status(s); s.Status != enum.DependencyApproved || s.DecidedBy == nil || !q.fetched(s.ID) {
		t.Errorf("the same command: %+v", s)
	}
	if o, c = status(o), status(c); o.Status != enum.DependencyWaiting || c.Status != enum.DependencyWaiting {
		t.Errorf("other files %q and changed files %q stay with a person", o.Status, c.Status)
	}
	if waiting, _ := e.Dependencies.WaitingDependencyRequests(t.Context()); len(waiting) != 2 {
		t.Errorf("waiting after the approval: %+v", waiting)
	}

	// The run that asked in other words hears it when it asks again, instead of a person.
	again, err := e.Dependencies.RequestDependencies(t.Context(), variant, dependencies.DependencyInput{Command: "go mod download all", Paths: []string{"go.mod"}}, false)
	if err != nil || again.ID != v.ID {
		t.Errorf("asking again for the replaced command: %+v, %v", again, err)
	}

	// Its change pauses, and its task continues once the approved command is fetched.
	if cs, err := e.Engineer.SubmitResult(t.Context(), variant, engineer.ResultInput{Summary: "Half done; the build needs modules."}); err != nil || cs.Status != enum.ChangeSetPaused {
		t.Fatalf("submit = %+v, %v", cs, err)
	}
	if _, err := e.Runs.Finish(t.Context(), variant.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.Engineer.ContinueAfterDependencies(t.Context(), variant.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(e.runsOf(t, *variant.WorkItemID)); n != 1 {
		t.Fatalf("continued before the approved command was fetched: %d runs", n)
	}
	e.fetch(t, d.ID, 0)
	all := e.runsOf(t, *variant.WorkItemID)
	if len(all) != 2 || all[0].ContinuesRunID == nil || *all[0].ContinuesRunID != variant.ID {
		t.Fatalf("runs after the fetch = %+v", all)
	}
	next, _, err := e.Runs.Start(t.Context(), all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"`go mod download all` with go.mod: not run. Lena Hoffmann approved `go mod download` with go.mod, go.sum for this repository instead",
		"Engineers approved for this repository: `go mod download` (with go.mod, go.sum).",
		"Zunft repeats `go mod download` (with go.mod, go.sum) before you start",
	} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, b.Prompt)
		}
	}
	if len(b.Dependencies) != 1 || b.Dependencies[0].Command != "go mod download" {
		t.Errorf("the continuing run repeats %+v", b.Dependencies)
	}
}

// An agent that asked in its own words and then with an approved command got what it needed: its
// first request stops waiting for a person, and its change doesn't pause for it. The deployment's
// commands need no one in any repository, as long as the files are the base commit's.
func TestDependenciesApprovedEverywhere(t *testing.T) {
	e := setup(t, 1_000_000)
	q := &depQueue{}
	e.Dependencies.Enable(q)
	e.Dependencies.ApproveEverywhere([]string{"go mod download"})
	run := e.EngineerRun(t, "Render the chart")

	guess := e.ask(t, run, "go mod download -x", goFiles, unchanged(goFiles), false)
	if guess.Status != enum.DependencyWaiting {
		t.Fatalf("a command that isn't listed waits: %+v", guess)
	}
	approved, err := e.Dependencies.ApprovedCommands(t.Context(), run.RepoID)
	if err != nil || len(approved) != 1 || approved[0].Command != "go mod download" {
		t.Fatalf("approved commands = %+v, %v", approved, err)
	}
	d := e.ask(t, run, "go mod download", goFiles, unchanged(goFiles), false)
	if d.Status != enum.DependencyApproved || !d.Automatic || !q.fetched(d.ID) {
		t.Fatalf("a listed command with unchanged files goes through: %+v", d)
	}
	if guess, _ = e.Dependencies.DependencyRequest(t.Context(), guess.ID); guess.Status != enum.DependencyReplaced || guess.DecidedBy != nil || guess.ReplacedBy == nil || *guess.ReplacedBy != d.ID {
		t.Errorf("the guess: %+v", guess)
	}
	if waiting, _ := e.Dependencies.WaitingDependencyRequests(t.Context()); len(waiting) != 0 {
		t.Errorf("waiting = %+v", waiting)
	}
	if cs, err := e.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Done."}); err != nil || cs.Status == enum.ChangeSetPaused {
		t.Errorf("the change waits for nobody: %+v, %v", cs, err)
	}

	// Changed files need a person with any command.
	next := e.EngineerRun(t, "Add a dependency")
	newMod := []dependencies.DependencyFile{{Path: "go.mod", Content: "module demo\n\nrequire example.com/x v1.0.0\n"}}
	c := e.ask(t, next, "go mod download", newMod, []dependencies.FileChange{{Path: "go.mod", Change: "changed"}}, false)
	if c.Status != enum.DependencyWaiting || !c.CommandApproved {
		t.Errorf("changed files with a listed command: %+v", c)
	}
}

// A rejection answers the same command with the same files for good: the identical requests that
// wait with it, and those of later runs, which never reach a person. Other files do.
func TestDependenciesRejectionRemembered(t *testing.T) {
	e := setup(t, 1_000_000)
	q := &depQueue{}
	e.Dependencies.Enable(q)
	one, two := e.EngineerRun(t, "One"), e.EngineerRun(t, "Two")
	npmFiles := []dependencies.DependencyFile{{Path: "package.json", Content: "{}\n"}}

	d := e.ask(t, one, "npm install", npmFiles, unchanged(npmFiles), false)
	same := e.ask(t, two, "npm install", npmFiles, unchanged(npmFiles), false)
	if _, err := e.Dependencies.DecideDependencies(t.Context(), e.User, d.ID, false, "The frontend isn't part of this."); err != nil {
		t.Fatal(err)
	}
	if same, _ = e.Dependencies.DependencyRequest(t.Context(), same.ID); same.Status != enum.DependencyRejected || same.DecidedBy == nil || same.DecisionReason != "The frontend isn't part of this." {
		t.Errorf("the identical request: %+v", same)
	}

	later := e.EngineerRun(t, "Three")
	r := e.ask(t, later, "npm install", npmFiles, unchanged(npmFiles), false)
	if r.Status != enum.DependencyRejected || r.DecidedBy != nil || q.fetched(r.ID) ||
		!strings.Contains(r.DecisionReason, "Lena Hoffmann rejected this command with these files on ") ||
		!strings.HasSuffix(r.DecisionReason, "Their reason: The frontend isn't part of this.") {
		t.Fatalf("the same request later: %+v", r)
	}
	// Nothing waited for a person, so the change doesn't pause.
	if cs, err := e.Engineer.SubmitResult(t.Context(), later, engineer.ResultInput{Summary: "Done without it."}); err != nil || cs.Status == enum.ChangeSetPaused {
		t.Errorf("the change: %+v, %v", cs, err)
	}
	// A repeat by the runner is skipped as before.
	if rep := e.ask(t, e.EngineerRun(t, "Four"), "npm install", npmFiles, unchanged(npmFiles), true); rep.Status != enum.DependencySkipped {
		t.Errorf("a repeat = %+v", rep)
	}
	// The files changed: that is a new question.
	newFiles := []dependencies.DependencyFile{{Path: "package.json", Content: "{\"dependencies\":{}}\n"}}
	if n := e.ask(t, e.EngineerRun(t, "Five"), "npm install", newFiles, []dependencies.FileChange{{Path: "package.json", Change: "changed"}}, false); n.Status != enum.DependencyWaiting {
		t.Errorf("changed files = %+v", n)
	}
}

// What people decided on a repository's dependencies can be taken back: a rejection that was
// forgotten lets the next such request reach a person again, and a command whose approval was
// removed waits like a new one.
func TestDependenciesTakenBack(t *testing.T) {
	e := setup(t, 1_000_000)
	q := &depQueue{}
	e.Dependencies.Enable(q)
	e.Dependencies.ApproveEverywhere([]string{"npm ci"})
	run := e.EngineerRun(t, "One")
	npmFiles := []dependencies.DependencyFile{{Path: "package.json", Content: "{}\n"}}

	rejected := e.ask(t, run, "npm install", npmFiles, unchanged(npmFiles), false)
	if _, err := e.Dependencies.DecideDependencies(t.Context(), e.User, rejected.ID, false, "Not for this ticket."); err != nil {
		t.Fatal(err)
	}
	approved := e.ask(t, run, "go mod download", goFiles, unchanged(goFiles), false)
	if _, err := e.Dependencies.DecideDependencies(t.Context(), e.User, approved.ID, true, ""); err != nil {
		t.Fatal(err)
	}

	d, err := e.Dependencies.RepoDecisions(t.Context(), run.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Commands) != 1 || d.Commands[0].Command != "go mod download" || !slices.Equal(d.Commands[0].Paths, []string{"go.mod", "go.sum"}) || d.Commands[0].ApprovedBy != "Lena Hoffmann" {
		t.Errorf("approved commands = %+v", d.Commands)
	}
	if !slices.Equal(d.Everywhere, []string{"npm ci"}) {
		t.Errorf("everywhere = %q", d.Everywhere)
	}
	if len(d.Rejections) != 1 || d.Rejections[0].ID != rejected.ID || d.Rejections[0].Command != "npm install" || d.Rejections[0].Reason != "Not for this ticket." || d.Rejections[0].RejectedBy != "Lena Hoffmann" {
		t.Fatalf("rejections = %+v", d.Rejections)
	}

	// The rejection is forgotten: the same request reaches a person again.
	if repo, err := e.Dependencies.ForgetRejection(t.Context(), e.User, rejected.ID); err != nil || repo != run.RepoID {
		t.Fatalf("forget = %s, %v", repo, err)
	}
	if _, err := e.Dependencies.ForgetRejection(t.Context(), e.User, rejected.ID); err == nil {
		t.Error("forgotten twice")
	}
	if again := e.ask(t, e.EngineerRun(t, "Two"), "npm install", npmFiles, unchanged(npmFiles), false); again.Status != enum.DependencyWaiting {
		t.Errorf("after forgetting the rejection: %+v", again)
	}

	// The approval is removed: the command waits like a new one, though its files were approved.
	if err := e.Dependencies.RemoveCommand(t.Context(), e.User, run.RepoID, "go mod download"); err != nil {
		t.Fatal(err)
	}
	if err := e.Dependencies.RemoveCommand(t.Context(), e.User, run.RepoID, "go mod download"); err == nil {
		t.Error("removed twice")
	}
	if again := e.ask(t, e.EngineerRun(t, "Three"), "go mod download", goFiles, unchanged(goFiles), false); again.Status != enum.DependencyWaiting || again.CommandApproved {
		t.Errorf("after removing the command: %+v", again)
	}
	if d, err = e.Dependencies.RepoDecisions(t.Context(), run.RepoID); err != nil || len(d.Commands) != 0 || len(d.Rejections) != 0 {
		t.Errorf("decisions afterwards = %+v, %v", d, err)
	}
}
