package mcpserver_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/runs"
	"zunft/internal/testdb"
)

// checkQueue plays the runner and the worker: once a request's check is queued, the worker finds
// the files unchanged and records it.
type checkQueue struct{ svc *agents.Set }

func (q checkQueue) EnqueueDependencyCheck(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	go func() {
		time.Sleep(50 * time.Millisecond) // after the transaction
		ctx := context.Background()
		d, _ := q.svc.Dependencies.DependencyRequest(ctx, id)
		files, _ := q.svc.Dependencies.DependencyFiles(ctx, id)
		content, cache := dependencies.DependencyKeys(d.RepoID, d.Command, files, "runner:1")
		_, _ = q.svc.Dependencies.RecordDependencyCheck(ctx, id, dependencies.DependencyCheck{
			Changes: []dependencies.FileChange{{Path: "go.mod", Change: "unchanged"}}, ContentKey: content, CacheKey: cache,
		})
	}()
	return nil
}

func (checkQueue) EnqueueDependencyFetch(context.Context, pgx.Tx, uuid.UUID) error { return nil }

// The agent asks for dependencies with a command that's new for the repository: the tool answers
// as soon as the worker has compared the files, and tells the Engineer not to wait for a person.
// Its description and its answer name the commands that need no one, so the agent can ask in
// those words instead (D120).
func TestRequestDependenciesOverMCP(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	svc.Dependencies.Enable(checkQueue{&svc})
	svc.Dependencies.ApproveEverywhere([]string{"go mod download all", "npm ci"})
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, _ := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	wi, _ := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "Render the chart", Start: true})
	run, token, err := svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mcpserver.RunHandler(svc, mem, nil, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)
	s, err := connect(t, srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// The runner sends the files while the tool waits.
	go func() {
		for i := 0; i < 100; i++ {
			work, _ := svc.Dependencies.DependencyWork(context.Background(), run)
			for _, w := range work {
				if w.Status == enum.DependencyFiles {
					_, _ = svc.Dependencies.UploadDependencyFiles(context.Background(), run, w.ID, []dependencies.DependencyFile{{Path: "go.mod", Content: "module demo\n"}}, nil)
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	start := time.Now()
	// A small model's habit: the files as one string.
	out, isErr := call(t, s, "request_dependencies", map[string]any{"command": "go mod download", "files": "go.mod", "reason": "to run the tests"})
	if isErr || out["status"] != "waiting" {
		t.Fatalf("answer = %v (error %v)", out, isErr)
	}
	note, _ := out["note"].(string)
	for _, want := range []string{
		"the command is new for this repository", "Don't wait", "submit_result",
		"These need no approval in this repository: `go mod download all`, `npm ci`. If one of them installs what you need, ask with it instead, exactly as written",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q: %s", want, note)
		}
	}
	tools, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "request_dependencies" && !strings.Contains(tool.Description, "Approved in every repository: `go mod download all`, `npm ci`.") {
			t.Errorf("the tool's description doesn't name the approved commands: %s", tool.Description)
		}
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("the tool took %s", d)
	}
}
