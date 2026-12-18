package dependencies_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// depQueue records the worker's part of dependency requests.
type depQueue struct {
	mu              sync.Mutex
	checks, fetches []uuid.UUID
}

func (q *depQueue) EnqueueDependencyCheck(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.checks = append(q.checks, id)
	return nil
}

func (q *depQueue) EnqueueDependencyFetch(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fetches = append(q.fetches, id)
	return nil
}

func (q *depQueue) fetched(id uuid.UUID) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Contains(q.fetches, id)
}

var goFiles = []dependencies.DependencyFile{{Path: "go.mod", Content: "module demo\n"}, {Path: "go.sum", Content: ""}}

func unchanged(files []dependencies.DependencyFile) []dependencies.FileChange {
	var out []dependencies.FileChange
	for _, f := range files {
		out = append(out, dependencies.FileChange{Path: f.Path, Change: "unchanged"})
	}
	return out
}

// ask goes through a request up to the worker's comparison: the agent asks, the runner sends the
// files, the worker compares them with the base commit (here: with the result given).
func (e *env) ask(t *testing.T, run runs.Run, command string, files []dependencies.DependencyFile, changes []dependencies.FileChange, replay bool) dependencies.DependencyRequest {
	t.Helper()
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	d, err := e.Dependencies.RequestDependencies(t.Context(), run, dependencies.DependencyInput{Command: command, Paths: paths, Reason: "to build"}, replay)
	if err != nil || d.Status != enum.DependencyFiles {
		t.Fatalf("request = %+v, %v", d, err)
	}
	if d, err = e.Dependencies.UploadDependencyFiles(t.Context(), run, d.ID, files, nil); err != nil || d.Status != enum.DependencyChecking {
		t.Fatalf("files = %+v, %v", d, err)
	}
	content, cache := dependencies.DependencyKeys(run.RepoID, command, files, "runner:1")
	d, err = e.Dependencies.RecordDependencyCheck(t.Context(), d.ID, dependencies.DependencyCheck{BaseSHA: strings.Repeat("a", 40), Changes: changes, ContentKey: content, CacheKey: cache})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// fetch does what the worker and the fetch sandbox do for an approved request.
func (e *env) fetch(t *testing.T, id uuid.UUID, exit int) dependencies.DependencyRequest {
	t.Helper()
	d, token, err := e.Dependencies.StartDependencyFetch(t.Context(), id)
	if err != nil || d.Status != enum.DependencyFetching {
		t.Fatalf("start fetch = %+v, %v", d, err)
	}
	if got, err := e.Dependencies.FetchForToken(t.Context(), token); err != nil || got.ID != id {
		t.Fatalf("the fetch token: %+v, %v", got, err)
	}
	if _, err := e.Runs.ActiveRunForToken(t.Context(), token); err == nil {
		t.Error("a fetch token works as a run token")
	}
	d, err = e.Dependencies.FinishDependencyFetch(t.Context(), id, dependencies.FetchResult{Holder: "worker-0", HolderURL: "http://10.0.0.7:8071", Bytes: 2048, ExitCode: exit, Output: "downloaded"})
	if err != nil || d.Status != enum.DependencyReady {
		t.Fatalf("finish fetch = %+v, %v", d, err)
	}
	if _, err := e.Dependencies.FetchForToken(t.Context(), token); err == nil {
		t.Error("the fetch token outlives the fetch")
	}
	return d
}

// A request a person decides doesn't hold the run up: the Engineer's change pauses, and once the
// decision is in and the fetch done, a new run continues the task. Approving also approves the
// command for the repository, so the continuing run's repeat goes through on its own.
func TestDependenciesApprovedLater(t *testing.T) {
	e := setup(t, 1_000_000)
	q := &depQueue{}
	e.Dependencies.Enable(q)
	run := e.EngineerRun(t, "Render the chart")

	d := e.ask(t, run, "go mod download", goFiles, unchanged(goFiles), false)
	if d.Status != enum.DependencyWaiting || d.Automatic || q.fetched(d.ID) {
		t.Fatalf("a new command waits for a person: %+v", d)
	}
	// Asking again waits for the same request.
	again, err := e.Dependencies.RequestDependencies(t.Context(), run, dependencies.DependencyInput{Command: "go mod download", Paths: []string{"go.sum", "./go.mod"}}, false)
	if err != nil || again.ID != d.ID {
		t.Errorf("asking again: %+v, %v", again, err)
	}
	waiting, err := e.Dependencies.WaitingDependencyRequests(t.Context())
	if err != nil || len(waiting) != 1 || waiting[0].Repo != "demo" || waiting[0].Role != "engineer" || waiting[0].WorkItemID == nil || waiting[0].CommandApproved {
		t.Fatalf("waiting = %+v, %v", waiting, err)
	}

	// The agent goes on and submits; its change pauses.
	cs, err := e.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Renders the chart; the tests need helm.sh."})
	if err != nil || cs.Status != enum.ChangeSetPaused {
		t.Fatalf("submit = %+v, %v", cs, err)
	}
	if _, err := e.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.Engineer.ContinueAfterDependencies(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(e.runsOf(t, *run.WorkItemID)); n != 1 {
		t.Fatalf("continued before the decision: %d runs", n)
	}

	// Hours later, a person approves; the fetch runs, and then the task continues.
	d, err = e.Dependencies.DecideDependencies(t.Context(), e.User, d.ID, true, "")
	if err != nil || d.Status != enum.DependencyApproved || !q.fetched(d.ID) {
		t.Fatalf("approve = %+v, %v", d, err)
	}
	if _, err := e.Dependencies.DecideDependencies(t.Context(), e.User, d.ID, false, "no"); err == nil {
		t.Error("decided twice")
	}
	if n := len(e.runsOf(t, *run.WorkItemID)); n != 1 {
		t.Fatalf("continued before the fetch: %d runs", n)
	}
	e.fetch(t, d.ID, 0)
	all := e.runsOf(t, *run.WorkItemID)
	if len(all) != 2 || all[0].ContinuesRunID == nil || *all[0].ContinuesRunID != run.ID || all[0].Status != enum.RunQueued || all[0].Reason != enum.RunDependencies {
		t.Fatalf("runs after the fetch = %+v", all)
	}
	if again := e.Engineer.ContinueAfterDependencies(t.Context(), run.ID); again != nil || len(e.runsOf(t, *run.WorkItemID)) != 2 {
		t.Error("continued twice")
	}
	if cs, _ := e.Engineer.ChangeSetForRun(t.Context(), run.ID); cs == nil || cs.Status != enum.ChangeSetContinued {
		t.Errorf("the paused change: %+v", cs)
	}

	// The continuing run: told where the previous one left off and what was decided, and it
	// repeats the request, which now goes through on its own.
	next, _, err := e.Runs.Start(t.Context(), all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Where the previous run left off", "the tests need helm.sh", "`go mod download` with go.mod, go.sum: approved by Lena Hoffmann"} {
		if !strings.Contains(b.Prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if b.Continue || len(b.Dependencies) != 1 || b.Dependencies[0].Command != "go mod download" {
		t.Errorf("briefing: continue %v, dependencies %+v", b.Continue, b.Dependencies)
	}
	r := e.ask(t, next, "go mod download", goFiles, unchanged(goFiles), true)
	if r.Status != enum.DependencyApproved || !r.Automatic || !q.fetched(r.ID) {
		t.Fatalf("the repeat = %+v", r)
	}
	// Fetched: the runner unpacks it into the run.
	e.fetch(t, r.ID, 0)
	work, err := e.Dependencies.DependencyWork(t.Context(), next)
	if err != nil || len(work) != 1 || work[0].Status != enum.DependencyReady || work[0].URL != "http://10.0.0.7:8071/deps/v1/"+r.ID.String()+"/result" {
		t.Fatalf("runner work = %+v, %v", work, err)
	}
	if r, err = e.Dependencies.DeliveredDependencies(t.Context(), next, r.ID, ""); err != nil || r.Status != enum.DependencyDelivered {
		t.Fatalf("delivered = %+v, %v", r, err)
	}
	if work, _ := e.Dependencies.DependencyWork(t.Context(), next); len(work) != 0 {
		t.Errorf("work left: %+v", work)
	}
}

// Changed dependency files need a person even for an approved command; a rejection continues the
// task with the reason, and a repeat that would need a person is skipped.
func TestDependenciesRejected(t *testing.T) {
	e := setup(t, 1_000_000)
	q := &depQueue{}
	e.Dependencies.Enable(q)
	run := e.EngineerRun(t, "Add a dependency")
	// The command is approved for the repository already.
	first := e.ask(t, run, "go mod download", goFiles, unchanged(goFiles), false)
	if _, err := e.Dependencies.DecideDependencies(t.Context(), e.User, first.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	e.fetch(t, first.ID, 0)

	changedFiles := []dependencies.DependencyFile{{Path: "go.mod", Content: "module demo\n\nrequire example.com/x v1.0.0\n"}}
	d := e.ask(t, run, "go mod download", changedFiles, []dependencies.FileChange{{Path: "go.mod", Change: "changed", Diff: "@@ -1 +1,3 @@\n module demo\n+\n+require example.com/x v1.0.0\n"}}, false)
	if d.Status != enum.DependencyWaiting {
		t.Fatalf("changed files wait for a person: %+v", d)
	}
	if d, err := e.Dependencies.DecideDependencies(t.Context(), e.User, d.ID, false, "Use the standard library."); err != nil || d.Status != enum.DependencyRejected {
		t.Fatalf("reject = %+v, %v", d, err)
	}
	if cs, err := e.Engineer.SubmitResult(t.Context(), run, engineer.ResultInput{Summary: "Half done."}); err != nil || cs.Status != enum.ChangeSetPaused {
		t.Fatalf("submit = %+v, %v", cs, err)
	}
	if _, err := e.Runs.Finish(t.Context(), run.ID, enum.RunSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.Engineer.ContinueAfterDependencies(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	all := e.runsOf(t, *run.WorkItemID)
	if len(all) != 2 {
		t.Fatalf("runs = %+v", all)
	}
	next, _, err := e.Runs.Start(t.Context(), all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Runs.Briefing(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.Prompt, "rejected by Lena Hoffmann. Their reason: Use the standard library. Do without it.") {
		t.Errorf("prompt: %s", b.Prompt)
	}
	// The same changed files again, as a repeat: skipped, never in the Inbox.
	r := e.ask(t, next, "go mod download", changedFiles, []dependencies.FileChange{{Path: "go.mod", Change: "changed"}}, true)
	if r.Status != enum.DependencySkipped {
		t.Errorf("repeat = %+v", r)
	}
	if waiting, _ := e.Dependencies.WaitingDependencyRequests(t.Context()); len(waiting) != 0 {
		t.Errorf("waiting = %+v", waiting)
	}
}

// A request for files the run doesn't have fails at once; one whose run ended before the files
// came is cancelled.
func TestDependenciesMissingFiles(t *testing.T) {
	e := setup(t, 1_000_000)
	e.Dependencies.Enable(&depQueue{})
	run := e.EngineerRun(t, "Something")
	d, err := e.Dependencies.RequestDependencies(t.Context(), run, dependencies.DependencyInput{Command: "npm ci", Paths: []string{"package.json"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.Dependencies.UploadDependencyFiles(t.Context(), run, d.ID, nil, []string{"package.json"}); err != nil || d.Status != enum.DependencyFailed || !strings.Contains(d.Error, "package.json") {
		t.Fatalf("missing = %+v, %v", d, err)
	}
	for _, bad := range []dependencies.DependencyInput{{Command: "", Paths: []string{"go.mod"}}, {Command: "go mod download", Paths: []string{"../x"}}} {
		if _, err := e.Dependencies.RequestDependencies(t.Context(), run, bad, false); err == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	d, err = e.Dependencies.RequestDependencies(t.Context(), run, dependencies.DependencyInput{Command: "go mod download", Paths: []string{"go.mod"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Runs.Finish(t.Context(), run.ID, enum.RunFailed, "stopped"); err != nil {
		t.Fatal(err)
	}
	if err := e.Dependencies.SweepDependencies(t.Context(), 30*60e9); err != nil {
		t.Fatal(err)
	}
	if d, _ = e.Dependencies.DependencyRequest(t.Context(), d.ID); d.Status != enum.DependencyCancelled {
		t.Errorf("after the run ended: %+v", d)
	}
}

// runsOf lists a ticket's runs, newest first.
func (e *env) runsOf(t *testing.T, workItem uuid.UUID) []runs.Run {
	t.Helper()
	rows, err := e.Pool.Query(t.Context(), `SELECT id FROM runs WHERE work_item_id = $1 ORDER BY created_at DESC`, workItem)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	var out []runs.Run
	for _, id := range ids {
		r, err := e.Runs.Run(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}
