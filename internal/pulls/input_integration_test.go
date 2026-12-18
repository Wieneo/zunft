package pulls_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"zunft/internal/cases"
	"zunft/internal/findings"

	"github.com/google/uuid"

	"zunft/internal/agents"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// started is a task the Engineer started on, with the helper that says where its card is.
func (e *env) started(t *testing.T, title string) (engineer.WorkItem, runs.Run, func(want string)) {
	t.Helper()
	wi, err := e.runs.Engineer.CreateWorkItem(t.Context(), e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.runs.Engineer.StartEngineer(t.Context(), e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	return wi, run, func(want string) {
		t.Helper()
		if got := e.where(t, wi); got != want {
			t.Fatalf("the card: %q, want %q", got, want)
		}
	}
}

func (e *env) run(t *testing.T, id uuid.UUID) runs.Run {
	t.Helper()
	r, err := e.runs.Runs.Run(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) changeSet(t *testing.T, id uuid.UUID) engineer.ChangeSet {
	t.Helper()
	cs, err := e.runs.Engineer.ChangeSet(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// A person's input sends a task back to the Engineer wherever it stands (D136). Before the push,
// the push that waits is taken back and a new run goes on from the change's commits. A run that
// is at work when more input comes is stopped, and the next one is told both. Once the change is
// pushed, the run starts from the head of the pull request, and its change goes onto that commit
// only. Each time the card is back in Implement, saying whose input it is, and the change makes
// the trip to Ship again.
func TestInputSendsATaskBack(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	cs1 := e.engineer(t, run, wi, "cents.go")
	it1, err := e.outbox.ProposeChangeSet(ctx, cs1)
	if err != nil {
		t.Fatal(err)
	}
	at("ship, ship: The change waits for your ack")

	// Before the push: the push is taken back, and a run goes on from the change's commits.
	second, err := e.outbox.SendBack(ctx, e.user, wi.ID, "  Round to cents, not to euros.  ")
	if err != nil {
		t.Fatal(err)
	}
	if second.Reason != enum.RunInput || second.ContinuesRunID == nil || *second.ContinuesRunID != run.ID {
		t.Fatalf("the run on the input: %+v", second)
	}
	at("implement, implement: Waits for a model slot, to go on with Lena Hoffmann's input")
	if it, _ := e.outbox.Get(ctx, it1.ID); it.Status != enum.OutboxWithdrawn || !strings.Contains(it.Reason, "Lena Hoffmann sent the task back") {
		t.Errorf("the push that waited: %s, %q", it.Status, it.Reason)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it1.ID); err == nil {
		t.Error("a push that was taken back can still be acked")
	}
	if cs := e.changeSet(t, cs1.ID); cs.Status != enum.ChangeSetContinued {
		t.Errorf("the change the input replaces: %s", cs.Status)
	}
	b, err := e.runs.Runs.Briefing(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != cs1.BaseSHA || !b.Continue {
		t.Errorf("it starts at %s (continue %v), want the change's base %s with its commits", b.Base, b.Continue, cs1.BaseSHA)
	}
	for _, want := range []string{"## What an engineer asks for now", "Lena Hoffmann sends the ticket back to you with this input:\n\nRound to cents, not to euros.", "nothing of them is pushed", "Added cents.go"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the briefing lacks %q:\n%s", want, b.Prompt)
		}
	}

	// More input while that run works: it is stopped, and the next run is told both.
	if second, _, err = e.runs.Runs.Start(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	at("implement, implement: The Engineer goes on with Lena Hoffmann's input")
	third, err := e.outbox.SendBack(ctx, e.user, wi.ID, "And add a test for negative amounts.")
	if err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, second.ID); r.Status != enum.RunCancelled || !strings.Contains(r.Error, "Lena Hoffmann gave input") {
		t.Errorf("the run that was at work: %s, %q", r.Status, r.Error)
	}
	if third.ContinuesRunID == nil || *third.ContinuesRunID != run.ID {
		t.Errorf("the next run goes on from %v, want the commits of %s", third.ContinuesRunID, run.ID)
	}
	if b, err = e.runs.Runs.Briefing(ctx, third); err != nil {
		t.Fatal(err)
	}
	early, late := strings.Index(b.Prompt, "Round to cents, not to euros."), strings.Index(b.Prompt, "And add a test for negative amounts.")
	if early < 0 || late < early || !strings.Contains(b.Prompt, "Earlier input that no change has answered yet") {
		t.Errorf("the briefing doesn't tell both inputs, the earlier first:\n%s", b.Prompt)
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || len(got.Inputs) != 2 || got.Inputs[0].Text != "Round to cents, not to euros." || got.Inputs[1].RunID != third.ID || got.Inputs[1].By != "Lena Hoffmann" {
		t.Fatalf("the task's inputs: %+v, %v", got.Inputs, err)
	}

	// The change it hands in makes the trip every change makes, and is the first on the branch.
	cs3 := e.engineer(t, third, wi, "cents_test.go")
	at("ship, ship: Proposing the push")
	if cs3.QARounds != 0 {
		t.Errorf("QA's rounds after a person's input: %d", cs3.QARounds)
	}
	if from, err := e.runs.Engineer.PushedFrom(ctx, cs3.RunID); err != nil || from != "" {
		t.Errorf("a change that isn't pushed yet goes onto %q, %v", from, err)
	}
	e.push(t, cs3)
	e.q.handled(t, e.svc)
	at("ship, ship: #1 waits for CI")

	// Once it is pushed: the run starts from the pull request's head, and the pushed change stays.
	fourth, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	at("implement, implement: Waits for a model slot, to go on with Lena Hoffmann's input")
	if fourth.ContinuesRunID != nil {
		t.Errorf("on a pushed change the run continues %v, want the branch's head", fourth.ContinuesRunID)
	}
	if cs := e.changeSet(t, cs3.ID); cs.Status != enum.ChangeSetReady {
		t.Errorf("the pushed change: %s", cs.Status)
	}
	if b, err = e.runs.Runs.Briefing(ctx, fourth); err != nil {
		t.Fatal(err)
	}
	if b.Base != cs3.HeadSHA || b.Continue {
		t.Errorf("it starts at %s (continue %v), want the pull request's head %s", b.Base, b.Continue, cs3.HeadSHA)
	}
	if !strings.Contains(b.Prompt, "is pushed as pull request #1") || !strings.Contains(b.Prompt, "Call it FormatCents.") || strings.Contains(b.Prompt, "Round to cents") {
		t.Errorf("the briefing on a pushed change:\n%s", b.Prompt)
	}
	cs4 := e.engineer(t, fourth, wi, "format_cents.go")
	if cs4.BaseSHA != cs3.HeadSHA {
		t.Fatalf("the change starts at %s, want %s", cs4.BaseSHA, cs3.HeadSHA)
	}
	if from, err := e.runs.Engineer.PushedFrom(ctx, cs4.RunID); err != nil || from != cs3.HeadSHA {
		t.Errorf("the change goes onto %q, %v; want only onto %s", from, err, cs3.HeadSHA)
	}
	if result := e.push(t, cs4); !strings.Contains(result, "Updated pull request #1") {
		t.Errorf("the push: %s", result)
	}
	e.q.handled(t, e.svc)
	at("ship, ship: #1 waits for CI")
	if head := git(t, e.gh.GitDir("example-org", "payments-api"), "rev-parse", "refs/heads/"+cs4.Branch); head != cs4.HeadSHA {
		t.Errorf("the branch on GitHub is at %s, want %s", head, cs4.HeadSHA)
	}
}

// replays hands in the change of a run that starts on the head of a branch someone else pushed
// to, as the runner makes it (D137): the commits of prev, which couldn't be pushed, replayed onto
// that head, with one more file when the run was also asked for something.
func (e *env) replays(t *testing.T, run runs.Run, wi engineer.WorkItem, prev engineer.ChangeSet, file string) engineer.ChangeSet {
	t.Helper()
	ctx := t.Context()
	if run.Status == enum.RunQueued {
		started, _, err := e.runs.Runs.Start(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		run = started
	}
	b, err := e.runs.Runs.Briefing(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Continue || b.Rebase != prev.HeadSHA || b.RebaseFrom != prev.BaseSHA {
		t.Fatalf("the run replays %s from %s (continue %v), want the commits of the change that couldn't be pushed, %s from %s", b.Rebase, b.RebaseFrom, b.Continue, prev.HeadSHA, prev.BaseSHA)
	}
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Put the change on top of the branch."}); err != nil {
		t.Fatal(err)
	}
	raw, err := e.runs.Engineer.Bundle(ctx, prev.ID)
	if err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(t.TempDir(), "previous.bundle")
	if err := os.WriteFile(previous, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "work")
	git(t, "", "clone", "-q", e.repo.Remote, work)
	git(t, work, "fetch", "-q", "origin", b.Base)
	git(t, work, "checkout", "-q", "-B", b.Branch, "FETCH_HEAD")
	base := git(t, work, "rev-parse", "HEAD")
	git(t, work, "fetch", "-q", previous, "+refs/heads/*:refs/zunft/previous/*")
	git(t, work, "rebase", "-q", "--onto", base, b.RebaseFrom, b.Rebase)
	git(t, work, "branch", "-f", b.Branch, "HEAD")
	git(t, work, "checkout", "-q", b.Branch)
	if file != "" {
		if err := os.WriteFile(filepath.Join(work, file), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, work, "add", "-A")
		git(t, work, "commit", "-q", "-m", "add "+file)
	}
	bundle := filepath.Join(t.TempDir(), "b.bundle")
	git(t, work, "bundle", "create", "-q", bundle, base+".."+b.Branch)
	packed, _ := os.ReadFile(bundle)
	cs, err := e.runs.Engineer.UploadChangeSet(ctx, run, engineer.Upload{Branch: b.Branch, BaseSHA: base, HeadSHA: git(t, work, "rev-parse", b.Branch), Bundle: packed})
	if err != nil {
		t.Fatal(err)
	}
	if cs, err = e.runs.Engineer.FinishCheck(ctx, cs.ID, []engineer.Check{{Name: "No secrets", OK: true}}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	return cs
}

// refused acks the push of a change after a colleague pushed to its branch: Zunft doesn't push
// over their commit, which is returned.
func (e *env) refused(t *testing.T, cs engineer.ChangeSet, theirFile string) string {
	t.Helper()
	ctx := t.Context()
	theirs, err := e.gh.Commit("example-org", "payments-api", cs.Branch, cs.Branch, map[string]string{theirFile: "package main\n"}, "theirs")
	if err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	// Not the last attempt: a branch someone else pushed to isn't tried again.
	if err := e.outbox.Execute(ctx, it.ID, false); err != nil {
		t.Fatal(err)
	}
	if it, _ = e.outbox.Get(ctx, it.ID); it.Status != enum.OutboxFailed || !strings.Contains(it.Error, "someone else pushed") {
		t.Fatalf("the push over a colleague's commit: %s, %q", it.Status, it.Error)
	}
	if p := e.gh.Pull("example-org", "payments-api", 1); p.HeadSHA != theirs {
		t.Fatalf("the branch is at %s, want the colleague's commit %s", p.HeadSHA, theirs)
	}
	return theirs
}

// A change that a person's input asked for is pushed only onto the commit it starts from. When a
// colleague pushed to the branch meanwhile, Zunft doesn't push over their commit, and the change
// isn't lost (D137): the Engineer puts it on top of what is on the branch now, and it makes the
// trip again, onto that head only. A run that fails at it is tried again at it.
func TestAChangeIsPutOnTopOfWhatOthersPushed(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	cs1 := e.engineer(t, run, wi, "cents.go")
	e.push(t, cs1)
	e.q.handled(t, e.svc)
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	cs2 := e.engineer(t, next, wi, "format_cents.go")
	theirs := e.refused(t, cs2, "theirs.go")
	e.q.handled(t, e.svc)

	// The Engineer is started on it, for nobody, and the card says what for.
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil {
		t.Fatalf("the task: %+v, %v", got, err)
	}
	carry := *got.LatestRun
	if carry.Reason != enum.RunMoved || carry.ContinuesRunID == nil || *carry.ContinuesRunID != next.ID || carry.Status != enum.RunQueued {
		t.Fatalf("the run after the refused push: %+v", carry)
	}
	at("implement, implement: Waits for a model slot, to put the change on top of what was pushed to #1 since")
	if cs := e.changeSet(t, cs2.ID); cs.Status != enum.ChangeSetContinued {
		t.Errorf("the change that couldn't be pushed: %s", cs.Status)
	}
	// The case's story says why the push didn't happen.
	d, err := cases.New(e.pool, e.runs, e.outbox, findings.New(e.pool), slog.Default()).Detail(ctx, wi.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	told := false
	for _, ev := range d.Timeline {
		told = told || (ev.Text == "couldn't carry out the push to example-org/payments-api" && strings.Contains(ev.Detail, "someone else pushed"))
	}
	if !told {
		t.Errorf("the timeline doesn't say that the push was refused: %+v", d.Timeline)
	}
	b, err := e.runs.Runs.Briefing(ctx, carry)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != theirs {
		t.Errorf("the run starts at %s, want the branch's new head %s", b.Base, theirs)
	}
	for _, want := range []string{"## The branch moved", "someone else pushed to the branch of this ticket's pull request #1", "replayed your commits onto the branch's new head, " + theirs[:8], "Added format_cents.go", "git rebase --continue"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the briefing lacks %q:\n%s", want, b.Prompt)
		}
	}

	// The run fails: the next one is for the same thing, not the task from its start.
	if carry, _, err = e.runs.Runs.Start(ctx, carry.ID); err != nil {
		t.Fatal(err)
	}
	at("implement, implement: The Engineer puts the change on top of what was pushed to #1 since")
	if _, err := e.runs.Runs.Finish(ctx, carry.ID, enum.RunFailed, "The model didn't answer."); err != nil {
		t.Fatal(err)
	}
	again, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Reason != enum.RunMoved || again.ContinuesRunID == nil || *again.ContinuesRunID != next.ID {
		t.Fatalf("the run after the failed one: %+v", again)
	}

	// Its change is the commits that couldn't be pushed, on top of the colleague's, and goes
	// onto their commit only.
	cs3 := e.replays(t, again, wi, cs2, "")
	if cs3.BaseSHA != theirs {
		t.Errorf("the change starts at %s, want %s", cs3.BaseSHA, theirs)
	}
	if from, err := e.runs.Engineer.PushedFrom(ctx, cs3.RunID); err != nil || from != theirs {
		t.Errorf("its change goes onto %q, %v; want only onto %s", from, err, theirs)
	}
	e.push(t, cs3)
	e.q.handled(t, e.svc)
	at("ship, ship: #1 waits for CI")
	if p := e.gh.Pull("example-org", "payments-api", 1); p.HeadSHA != cs3.HeadSHA {
		t.Errorf("the pull request is at %s, want the change %s", p.HeadSHA, cs3.HeadSHA)
	}
	remote := e.gh.GitDir("example-org", "payments-api")
	for _, f := range []string{"cents.go", "format_cents.go", "theirs.go"} {
		git(t, remote, "cat-file", "-e", cs3.HeadSHA+":"+f)
	}
}

// Input on a task whose latest commits couldn't be pushed because a colleague pushed to the
// branch: the run starts on the branch's new head with those commits replayed onto it, and is
// told so with the input (D137). It takes the place of the run Zunft started on its own.
func TestInputOnAMovedBranch(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	cs1 := e.engineer(t, run, wi, "cents.go")
	e.push(t, cs1)
	e.q.handled(t, e.svc)
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Call it FormatCents.")
	if err != nil {
		t.Fatal(err)
	}
	cs2 := e.engineer(t, next, wi, "format_cents.go")
	theirs := e.refused(t, cs2, "theirs.go")
	e.q.handled(t, e.svc)
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.Reason != enum.RunMoved {
		t.Fatalf("the task: %+v, %v", got, err)
	}
	carry := *got.LatestRun

	third, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Keep their file, and add a test.")
	if err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, carry.ID); r.Status != enum.RunCancelled {
		t.Errorf("the run Zunft started on its own: %s", r.Status)
	}
	if third.Reason != enum.RunInput || third.ContinuesRunID == nil || *third.ContinuesRunID != next.ID {
		t.Fatalf("the run on the input: %+v", third)
	}
	at("implement, implement: Waits for a model slot, to go on with Lena Hoffmann's input")
	b, err := e.runs.Runs.Briefing(ctx, third)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != theirs {
		t.Errorf("the run starts at %s, want the branch's new head %s", b.Base, theirs)
	}
	for _, want := range []string{"## What an engineer asks for now", "couldn't be pushed: someone else pushed to the branch of this ticket's pull request #1", "Finish the replay first, then do what is asked for here.", "Keep their file, and add a test.", "Added format_cents.go"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the briefing lacks %q:\n%s", want, b.Prompt)
		}
	}
	if strings.Contains(b.Prompt, "## The branch moved") {
		t.Errorf("the briefing tells of the moved branch twice:\n%s", b.Prompt)
	}
	cs3 := e.replays(t, third, wi, cs2, "cents_test.go")
	if from, err := e.runs.Engineer.PushedFrom(ctx, cs3.RunID); err != nil || from != theirs {
		t.Errorf("its change goes onto %q, %v; want only onto %s", from, err, theirs)
	}
	e.push(t, cs3)
	remote := e.gh.GitDir("example-org", "payments-api")
	for _, f := range []string{"cents.go", "format_cents.go", "theirs.go", "cents_test.go"} {
		git(t, remote, "cat-file", "-e", cs3.HeadSHA+":"+f)
	}
}

// A rebase of the branch whose push is refused because a colleague pushed isn't put on top of
// their commits: it doesn't start where the branch was, so it can't be replayed, and Zunft
// starts nothing over someone else's commits there (D133). Input on the task then starts on the
// branch's new head without the rebase.
func TestARefusedRebaseIsNotReplayed(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, _ := e.started(t, "Show cents")
	cs1 := e.engineer(t, run, wi, "cents.go")
	e.push(t, cs1)
	e.q.handled(t, e.svc)
	// Main moves so that the branch can't merge, and the Engineer rebases it.
	if _, err := e.gh.Commit("example-org", "payments-api", "main", "", map[string]string{"cents.go": "package main\n\nconst cents = 0\n"}, "Move cents"); err != nil {
		t.Fatal(err)
	}
	e.cacheSync(t)
	if err := e.svc.Conflicts(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || got.LatestRun == nil || got.LatestRun.Reason != enum.RunConflict {
		t.Fatalf("the rebase: %+v, %v", got.LatestRun, err)
	}
	rebase := *got.LatestRun
	cs2 := e.engineer(t, rebase, wi, "rebased.go")
	theirs := e.refused(t, cs2, "theirs.go")
	e.q.handled(t, e.svc)
	if got, err = e.runs.Engineer.WorkItem(ctx, wi.ID); err != nil || got.LatestRun == nil || got.LatestRun.ID != rebase.ID {
		t.Fatalf("after the refused rebase the task's latest run is %+v, %v; want the rebase's own", got.LatestRun, err)
	}

	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Keep their file.")
	if err != nil {
		t.Fatal(err)
	}
	if next.ContinuesRunID != nil {
		t.Errorf("the run on the input goes on from %v, want the branch's head without the rebase", next.ContinuesRunID)
	}
	b, err := e.runs.Runs.Briefing(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != theirs || b.Continue || b.Rebase != "" {
		t.Errorf("the run starts at %s (continue %v, rebase %q), want the branch's new head %s as it is", b.Base, b.Continue, b.Rebase, theirs)
	}
	if !strings.Contains(b.Prompt, "is pushed as pull request #1") || strings.Contains(b.Prompt, "replayed") {
		t.Errorf("the briefing:\n%s", b.Prompt)
	}
	if from, err := e.runs.Engineer.PushedFrom(ctx, next.ID); err != nil || from != theirs {
		t.Errorf("its change goes onto %q, %v; want only onto %s", from, err, theirs)
	}
}

// Rejecting a push can send the change back with the reason: the Engineer goes on from the
// change's commits and is told who rejected it and why. Without that, the change ends there.
func TestRejectedPushGoesBackWithItsReason(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	cs := e.engineer(t, run, wi, "cents.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if it, err = e.outbox.Reject(ctx, e.user, it.ID, "The fix belongs in the caller, not in Format.", true); err != nil || it.Status != enum.OutboxRejected {
		t.Fatalf("reject and send back: %+v, %v", it, err)
	}
	at("implement, implement: Waits for a model slot, to go on with Lena Hoffmann's input")
	got, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil || len(got.Inputs) != 1 || !got.Inputs[0].RejectedPush || got.LatestRun == nil || got.LatestRun.Reason != enum.RunInput {
		t.Fatalf("the task: inputs %+v, run %+v, %v", got.Inputs, got.LatestRun, err)
	}
	if c := e.changeSet(t, cs.ID); c.Status != enum.ChangeSetContinued {
		t.Errorf("the rejected change: %s", c.Status)
	}
	b, err := e.runs.Runs.Briefing(ctx, *got.LatestRun)
	if err != nil {
		t.Fatal(err)
	}
	if b.Base != cs.BaseSHA || !b.Continue || !strings.Contains(b.Prompt, "Lena Hoffmann rejected the push of your change and sends it back to you with this reason:\n\nThe fix belongs in the caller, not in Format.") {
		t.Errorf("the briefing (base %s, continue %v):\n%s", b.Base, b.Continue, b.Prompt)
	}

	// Rejected without sending it back, the change ends there, as before.
	other, run2, at2 := e.started(t, "Show euros")
	cs2 := e.engineer(t, run2, other, "euros.go")
	it2, err := e.outbox.ProposeChangeSet(ctx, cs2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Reject(ctx, e.user, it2.ID, "Not needed.", false); err != nil {
		t.Fatal(err)
	}
	at2("done, done: The push was rejected")
	if w, _ := e.runs.Engineer.WorkItem(ctx, other.ID); len(w.Inputs) != 0 || w.LatestRun.ID != run2.ID {
		t.Errorf("a plain rejection started something: %+v, %+v", w.Inputs, w.LatestRun)
	}
}

// Input is refused where it couldn't do what it says, and it says why.
func TestInputRefused(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	refused := func(wi engineer.WorkItem, text, want string) {
		t.Helper()
		_, err := e.outbox.SendBack(ctx, e.user, wi.ID, text)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("input: %v, want it refused with %q", err, want)
		}
	}
	// The Engineer never started.
	fresh, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Not started"})
	if err != nil {
		t.Fatal(err)
	}
	refused(fresh, "Do it differently.", "hasn't started on this task")

	wi, run, _ := e.started(t, "Show cents")
	refused(wi, "  ", "1 to 4000 characters")
	// Zunft is checking what the run just handed in.
	if run, _, err = e.runs.Runs.Start(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Added cents"}); err != nil {
		t.Fatal(err)
	}
	refused(wi, "Do it differently.", "is checking the change")

	// The change is being pushed.
	other, run2, _ := e.started(t, "Show euros")
	cs := e.engineer(t, run2, other, "euros.go")
	it, err := e.outbox.ProposeChangeSet(ctx, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	refused(other, "Do it differently.", "is being pushed")
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	// Its pull request is merged: more is a new case.
	if err := e.gh.SetPull("example-org", "payments-api", 1, "merged"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	refused(other, "Do it differently.", "Pull request #1 of this task is merged")
	if w, _ := e.runs.Engineer.WorkItem(ctx, other.ID); len(w.Inputs) != 0 || w.LatestRun.ID != run2.ID {
		t.Errorf("a refused input left something: %+v, %+v", w.Inputs, w.LatestRun)
	}
}

// On a task whose Engineer asks a question, the input is the answer.
func TestInputAnswersTheQuestion(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	run, _, err := e.runs.Runs.Start(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	asked, err := e.runs.Engineer.SubmitResult(ctx, run, engineer.ResultInput{Summary: "Looked at Format", Question: "Round half up or half even?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	at("implement, implement: The Engineer asks you something")
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Half even.")
	if err != nil {
		t.Fatal(err)
	}
	if next.Reason != enum.RunAnswer {
		t.Errorf("the run: %s, want it to go on with the answer", next.Reason)
	}
	if cs := e.changeSet(t, asked.ID); cs.Answer != "Half even." || cs.Status != enum.ChangeSetContinued {
		t.Errorf("the question: answer %q, %s", cs.Answer, cs.Status)
	}
	if w, _ := e.runs.Engineer.WorkItem(ctx, wi.ID); len(w.Inputs) != 0 {
		t.Errorf("an answer is recorded as input too: %+v", w.Inputs)
	}
}

// A run on a person's input that fails is tried again on that input: by a person, and by Zunft's
// own retry. It doesn't start the task over.
func TestFailedInputRunIsTriedAgainOnTheInput(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, run, _ := e.started(t, "Show cents")
	e.engineer(t, run, wi, "cents.go")
	on, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Round to cents.")
	if err != nil {
		t.Fatal(err)
	}
	fail := func(id uuid.UUID) {
		t.Helper()
		if _, _, err := e.runs.Runs.Start(ctx, id); err != nil {
			t.Fatal(err)
		}
		if _, err := e.runs.Runs.Finish(ctx, id, enum.RunFailed, "the model didn't answer"); err != nil {
			t.Fatal(err)
		}
	}
	same := func(next runs.Run) {
		t.Helper()
		if next.Reason != enum.RunInput || next.ContinuesRunID == nil || *next.ContinuesRunID != run.ID {
			t.Fatalf("the run that tries again: %+v", next)
		}
		w, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
		if err != nil || len(w.Inputs) != 1 || w.Inputs[0].RunID != next.ID {
			t.Fatalf("the input is with %+v, want with run %s: %v", w.Inputs, next.ID, err)
		}
		b, err := e.runs.Runs.Briefing(ctx, next)
		if err != nil || !b.Continue || !strings.Contains(b.Prompt, "Round to cents.") {
			t.Errorf("its briefing (continue %v, %v):\n%s", b.Continue, err, b.Prompt)
		}
	}
	fail(on.ID)
	again, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	same(again)
	fail(again.ID)
	if n, err := e.runs.Engineer.RetryTickets(ctx, runs.Retry{After: 0, Times: 5}); err != nil || n != 1 {
		t.Fatalf("Zunft's retry: %d, %v", n, err)
	}
	w, err := e.runs.Engineer.WorkItem(ctx, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	same(*w.LatestRun)
}

// Input while QA reviews the change: QA's run is stopped with the Engineer's, the change goes no
// further, and what QA's run leaves behind doesn't move it.
func TestInputWhileQAReviews(t *testing.T) {
	e := setupWith(t, func(c *agents.Config) { c.Engineer.QABeforeAck = true })
	ctx := t.Context()
	wi, run, at := e.started(t, "Show cents")
	cs := e.engineer(t, run, wi, "cents.go")
	at("review, review: QA waits for a model slot")
	full := e.changeSet(t, cs.ID)
	if full.QA == nil {
		t.Fatal("no QA run on the change")
	}
	next, err := e.outbox.SendBack(ctx, e.user, wi.ID, "Round to cents.")
	if err != nil {
		t.Fatal(err)
	}
	at("implement, implement: Waits for a model slot, to go on with Lena Hoffmann's input")
	if r := e.run(t, full.QA.RunID); r.Status != enum.RunCancelled {
		t.Errorf("QA's run: %s", r.Status)
	}
	if moved, err := e.runs.Engineer.MoveReviewedChangeSet(ctx, cs.ID); err != nil || moved != nil {
		t.Errorf("QA's stopped run moved the change on: %+v, %v", moved, err)
	}
	if c := e.changeSet(t, cs.ID); c.Status != enum.ChangeSetContinued {
		t.Errorf("the change: %s", c.Status)
	}
	if next.ContinuesRunID == nil || *next.ContinuesRunID != run.ID {
		t.Errorf("the run goes on from %v", next.ContinuesRunID)
	}
	// What the input asked for is reviewed like a new change: QA's count starts again.
	cs2 := e.engineer(t, next, wi, "round.go")
	if cs2.Status != enum.ChangeSetReviewing || cs2.QARounds != 0 {
		t.Errorf("the new change: %s, round %d", cs2.Status, cs2.QARounds)
	}
}
