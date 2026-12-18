package pulls_test

import (
	"log/slog"
	"testing"

	"zunft/internal/cases"
	"zunft/internal/db/dbq"
	"zunft/internal/engineer"
	"zunft/internal/findings"
	"zunft/internal/pipeline"
)

// where is where the task's card and its case stand on the board: "lane, stage: status". It also
// checks that the code that decides what a case's tasks do together reads the task as the board
// does: both ask pipeline.Task, the board with the push and the decisions added.
func (e *env) where(t *testing.T, wi engineer.WorkItem) string {
	t.Helper()
	ctx := t.Context()
	board := cases.New(e.pool, e.runs, e.outbox, findings.New(e.pool), slog.Default())
	c, err := board.Get(ctx, wi.CaseID)
	if err != nil || len(c.Tickets) != 1 {
		t.Fatalf("the case: %+v, %v", c, err)
	}
	tk := c.Tickets[0]
	tasks, err := e.runs.Engineer.CaseTasks(ctx, dbq.New(e.pool), wi.CaseID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("the case's tasks: %+v, %v", tasks, err)
	}
	switch decided := tasks[0].Standing().Stage; {
	case tk.Stage.Before(pipeline.StageShip) && decided != tk.Stage:
		t.Errorf("the board shows the task in %s, and what starts reviews and pushes reads %s", tk.Stage, decided)
	case !tk.Stage.Before(pipeline.StageShip) && decided.Before(pipeline.StageShip):
		t.Errorf("the board shows the task in %s, and what starts reviews and pushes reads %s", tk.Stage, decided)
	}
	return string(c.Column) + ", " + string(tk.Stage) + ": " + tk.Status
}

// A pushed change whose checks fail goes back to the Engineer, and the fix makes the trip every
// change makes: its card is in Implement while the fix is made and checked, and back in Ship
// with it. It says what the run is for at each step, and it isn't in Ship one moment and in
// Implement the next while one run works (D135).
func TestAFixMakesTheTripAgain(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	wi, err := e.runs.Engineer.CreateWorkItem(ctx, e.user, engineer.WorkItemInput{RepoID: e.repo.ID, Title: "Show cents"})
	if err != nil {
		t.Fatal(err)
	}
	at := func(want string) {
		t.Helper()
		if got := e.where(t, wi); got != want {
			t.Fatalf("the card: %q, want %q", got, want)
		}
	}
	at("implement, implement: Not started")
	run, err := e.runs.Engineer.StartEngineer(ctx, e.user, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	at("implement, implement: Waits for a model slot")
	cs := e.engineer(t, run, wi, "cents.go")
	at("ship, ship: Proposing the push")
	e.push(t, cs)
	e.q.handled(t, e.svc)
	at("ship, ship: #1 waits for CI")

	// CI fails: Zunft sends the task back to the Engineer, and the card says what for.
	if err := e.gh.FinishChecks("example-org", "payments-api", cs.HeadSHA, map[string]string{"test": "--- FAIL: TestCents\nFAIL"}); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	e.looked(t)
	ck := e.checks(t, wi)
	if ck == nil || ck.RunID == nil {
		t.Fatalf("no fix started: %+v", ck)
	}
	at("implement, implement: Waits for a model slot, to fix failed checks on #1")
	fix, _, err := e.runs.Runs.Start(ctx, *ck.RunID)
	if err != nil {
		t.Fatal(err)
	}
	at("implement, implement: The Engineer fixes failed checks on #1")
	fixCS := e.engineer(t, fix, wi, "cents_fix.go")
	at("ship, ship: Proposing the push")
	// Zunft pushes the fix on its own: nobody is asked (D140).
	if it, err := e.outbox.ProposeChangeSet(ctx, fixCS); err != nil || !it.WithoutAck {
		t.Fatalf("the fix's push: %+v, %v", it, err)
	}
	at("ship, ship: Pushing")
	e.push(t, fixCS)
	e.q.handled(t, e.svc)
	at("ship, ship: #1 waits for CI")
}
