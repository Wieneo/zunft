package mcpserver_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/compactor"
	"zunft/internal/core"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/indexer"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/qa"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

type noQueue struct{ runstest.NoQueue }

// A QA run submits its review over MCP; slips a small model makes don't lose the review.
func TestSubmitReviewOverMCP(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, QA: qa.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, err := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	if err != nil {
		t.Fatal(err)
	}
	rr, err := svc.QA.CreateReviewRequest(t.Context(), lena, qa.ReviewRequestInput{RepoID: repo.ID, Title: "x", Base: "main", Head: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.QA.StartReview(t.Context(), rr.ID, lena.ID, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	rr, _ = svc.QA.ReviewRequest(t.Context(), rr.ID)
	run, token, err := svc.Runs.Start(t.Context(), rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mcpserver.RunHandler(svc, mem, nil, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)

	if _, err := connect(t, srv.URL, "zrt_wrong"); err == nil {
		t.Fatal("a wrong run token must be refused")
	}
	s, err := connect(t, srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// What a small model really sent: the comments as a JSON string, with a line range.
	_, isErr := call(t, s, "submit_review", map[string]any{
		"verdict": "comment",
		"summary": "Adds Median but breaks Average's empty check.",
		"comments": `[{"severity": "blocker", "path": "stats/stats.go", "line": 13-19, "body": "Average lost its empty check."},` +
			`{"severity": "minor", "path": "stats/stats.go", "line": "22", "body": "Median sorts its input."}]`,
		"missingTests": "Median with an empty slice",
	})
	if isErr {
		t.Fatal("a review with common slips must be accepted")
	}
	rv, err := svc.QA.ReviewForRun(t.Context(), run.ID)
	if err != nil || rv == nil {
		t.Fatalf("review: %v %v", rv, err)
	}
	if len(rv.Comments) != 2 || rv.Comments[0].Line != 13 || rv.Comments[1].Line != 22 || rv.MissingTests[0] != "Median with an empty slice" {
		t.Errorf("review = %+v", rv)
	}
	if _, isErr := call(t, s, "submit_review", map[string]any{"verdict": "approve", "summary": "again"}); !isErr {
		t.Error("a second submit must fail")
	}

	// Every call is in the transcript, the failed one too.
	events, _ := svc.Runs.Events(t.Context(), run.ID, 0, 100)
	var tools []string
	for _, e := range events {
		if e.Kind == "tool" {
			tools = append(tools, string(e.Data))
		}
	}
	if len(tools) != 2 || !strings.Contains(tools[1], `"failed": true`) {
		t.Errorf("tool events = %v", tools)
	}
}

// Each role sees only its own submit tool; the Engineer submits a result over MCP.
func TestRoleTools(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{
		Runs:      runs.Config{TokenBudget: 1000, AllowLocalRepos: true},
		Indexer:   indexer.Config{Timeout: time.Hour},
		Audit:     audit.Config{Timeout: time.Hour},
		Compactor: compactor.Config{Timeout: time.Hour},
		Architect: architect.Config{Timeout: time.Hour},
		Engineer:  engineer.Config{Timeout: time.Hour},
		QA:        qa.Config{Timeout: time.Hour},
	}, noQueue{}, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, _ := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	rr, _ := svc.QA.CreateReviewRequest(t.Context(), lena, qa.ReviewRequestInput{RepoID: repo.ID, Title: "x", Base: "main", Head: "main"})
	wi, _ := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "Add Median", Start: true})
	_ = svc.QA.StartReview(t.Context(), rr.ID, lena.ID, time.Time{}, nil)
	rr, _ = svc.QA.ReviewRequest(t.Context(), rr.ID)
	_, qaToken, _ := svc.Runs.Start(t.Context(), rr.LatestRun.ID)
	engRun, engToken, err := svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mcpserver.RunHandler(svc, mem, nil, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)

	toolNames := func(token string) string {
		s, err := connect(t, srv.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		res, err := s.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range res.Tools {
			names = append(names, tool.Name)
		}
		return strings.Join(names, " ")
	}
	if got := toolNames(qaToken); !strings.Contains(got, "submit_review") || strings.Contains(got, "submit_result") {
		t.Errorf("QA tools: %s", got)
	}
	if got := toolNames(engToken); !strings.Contains(got, "submit_result") || strings.Contains(got, "submit_review") {
		t.Errorf("Engineer tools: %s", got)
	}

	// The Indexer: its own submit tool, and a summary submitted over MCP.
	if err := svc.Runs.RecordSync(t.Context(), repo.ID, strings.Repeat("c", 40), nil); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Indexer.StartSummaries(t.Context(), indexer.SummaryLimits{Refresh: time.Hour, Retry: runs.Retry{After: time.Hour, Times: 3}}); err != nil || n != 1 {
		t.Fatalf("start a summary: %d, %v", n, err)
	}
	st, _ := svc.Indexer.SummaryState(t.Context(), repo.ID)
	_, idxToken, err := svc.Runs.Start(t.Context(), *st.Pending.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(idxToken); !strings.Contains(got, "submit_summary") || strings.Contains(got, "submit_review") || !strings.Contains(got, "search_memory") {
		t.Errorf("Indexer tools: %s", got)
	}
	is, err := connect(t, srv.URL, idxToken)
	if err != nil {
		t.Fatal(err)
	}
	defer is.Close()
	// As a small model sends it: lists of objects as strings, one object instead of a list. The
	// harness checks the arguments against the tool's schema before Zunft sees them, so the
	// schema must take these too.
	args := map[string]any{
		"purpose": "A demo repository for Zunft's tests, with a single statistics package.",
		"kind":    "library", "languages": "Go", "structure": "stats/: the package",
		"services":    `[{"name": "stats", "owners": "@platform-team", "evidence": ["go.mod"]}]`,
		"connections": `{"to": "payments-deploy", "kind": "deploys", "path": "clusters/prod.yaml", "line": 6, "quote": "gitlab.example.com/payments/payments-deploy"}`,
		"unmatched":   `{"reference": "git.example.com/a", "kind": "deploys", "path": "x.yaml", "line": 1}, {"reference": "git.example.com/b", "kind": "calls", "path": "x.yaml", "line": 2}`,
	}
	tools, err := is.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name != "submit_summary" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var schema jsonschema.Schema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(args); err != nil {
			t.Errorf("the schema refuses what Zunft repairs: %v", err)
		}
	}
	if out, isErr := call(t, is, "submit_summary", args); isErr || !strings.Contains(out["note"].(string), "Summary submitted") {
		t.Errorf("submit_summary: %v (error %v)", out, isErr)
	}
	if st, _ = svc.Indexer.SummaryState(t.Context(), repo.ID); st.Latest == nil || st.Latest.Fields.Structure[0].Path != "stats/" ||
		len(st.Latest.Fields.Services) != 1 || st.Latest.Fields.Services[0].Owners[0] != "@platform-team" ||
		len(st.Latest.Fields.Connections) != 1 || st.Latest.Fields.Connections[0].Line != 6 || len(st.Latest.Fields.Unmatched) != 2 {
		t.Errorf("stored summary: %+v", st.Latest.Fields)
	}

	// The Compactor (D90): its tools over MCP, as a run uses them.
	if ok, err := svc.Compactor.StartCompaction(t.Context(), compactor.CompactionStart{Repo: repo.ID, Findings: []uuid.UUID{uuid.New()}, Key: "k"}); err != nil || !ok {
		t.Fatalf("start a check: %v, %v", ok, err)
	}
	runList, _ := svc.Runs.ListRuns(t.Context(), 10)
	var cmpID uuid.UUID
	for _, r := range runList {
		if r.Role == "compactor" {
			cmpID = r.ID
		}
	}
	_, cmpToken, err := svc.Runs.Start(t.Context(), cmpID)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(cmpToken); !strings.Contains(got, "judge_finding") || !strings.Contains(got, "submit_compaction") ||
		!strings.Contains(got, "search_memory") || strings.Contains(got, "report_finding") {
		t.Errorf("Compactor tools: %s", got)
	}
	cs, err := connect(t, srv.URL, cmpToken)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if out, isErr := call(t, cs, "submit_compaction", map[string]any{"note": "Read nothing; the test has no related repositories."}); isErr || !strings.Contains(out["note"].(string), "Check submitted") {
		t.Errorf("submit_compaction: %v (error %v)", out, isErr)
	}
	// The Auditor (D81): a finding reported with its line as a small model sends it, a string or
	// a range. The harness refuses what the schema doesn't take, and the agent then never submits.
	au, err := svc.Audit.AuditNow(t.Context(), lena, repo.ID)
	if err != nil || au.RunID == nil {
		t.Fatalf("Audit now: %+v, %v", au, err)
	}
	_, audToken, err := svc.Runs.Start(t.Context(), *au.RunID)
	if err != nil {
		t.Fatal(err)
	}
	as, err := connect(t, srv.URL, audToken)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	finding := map[string]any{
		"category": "security", "severity": "high", "title": "The query is built from user input",
		"explanation": "Balance puts the account's name into the SQL text, so a name can change the query.",
		"path":        "store.go",
	}
	for i, line := range []any{11, "11", "11-14"} {
		finding["line"] = line
		want := fmt.Sprintf("Finding %d recorded", i+1)
		if out, isErr := call(t, as, "report_finding", finding); isErr || !strings.Contains(fmt.Sprint(out["note"]), want) {
			t.Errorf("report_finding with line %#v: %v (error %v)", line, out, isErr)
		}
	}

	s, err := connect(t, srv.URL, engToken)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// An argument the tool doesn't use, as models add from OpenCode's shell tool, is ignored.
	if _, isErr := call(t, s, "search_memory", map[string]any{"query": "median", "description": "Search the team's memory"}); isErr {
		t.Error("an unknown argument must be ignored, not refused")
	}
	if _, isErr := call(t, s, "submit_result", map[string]any{"summary": "Added Median with tests.", "description": "Submit"}); isErr {
		t.Fatal("submit_result failed")
	}
	if cs, err := svc.Engineer.ChangeSetForRun(t.Context(), engRun.ID); err != nil || cs == nil || cs.Status != enum.ChangeSetPending {
		t.Errorf("change set = %+v, %v", cs, err)
	}
}

// hostHeader sends requests with another Host header, as the Docker gateway does.
type hostHeader struct {
	host  string
	token string
}

func (h hostHeader) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = h.host
	r.Header.Set("Authorization", "Bearer "+h.token)
	return http.DefaultTransport.RoundTrip(r)
}

// On a laptop, runs reach Zunft through the Docker gateway: over loopback, with the Host header
// run-gateway:8071. The run's MCP must answer them.
func TestRunMCPThroughGateway(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, _ := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	wi, _ := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "x", Start: true})
	_, token, err := svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mcpserver.RunHandler(svc, mem, nil, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "opencode", Version: "test"}, nil)
	s, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: hostHeader{host: "run-gateway:8071", token: token}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect through the gateway: %v", err)
	}
	defer s.Close()
	res, err := s.ListTools(t.Context(), nil)
	if err != nil || len(res.Tools) == 0 {
		t.Fatalf("tools: %v, %v", res, err)
	}
}

// An Engineer run disputes a confirmed memory with refute_memory; the entry keeps serving until
// an engineer decides, and the same entry is disputed only once.
func TestRefuteMemoryOverMCP(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	svc := agents.New(pool, agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, Engineer: engineer.Config{Timeout: time.Hour}}, noQueue{}, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	mira, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "mira", DisplayName: "Mira"})
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	repo, _ := svc.Runs.AddRepo(t.Context(), lena, runs.RepoInput{Name: "demo", Remote: dir})
	wi, _ := svc.Engineer.CreateWorkItem(t.Context(), lena, engineer.WorkItemInput{RepoID: repo.ID, Title: "x", Start: true})
	_, token, err := svc.Runs.Start(t.Context(), wi.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}

	// A confirmed shared memory to dispute.
	stored, err := mem.Propose(t.Context(), core.UserActor(lena), nil, memory.ProposeInput{
		Text: "billing-api's integration tests need the ledger stub running", Scope: memory.Repo, ScopeRef: "billing-api",
	})
	if err != nil || len(stored) != 1 {
		t.Fatal(err)
	}
	if _, err := mem.Confirm(t.Context(), mira, stored[0].ID); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(mcpserver.RunHandler(svc, mem, nil, nil, "test", slog.Default()))
	t.Cleanup(srv.Close)

	s, err := connect(t, srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, isErr := call(t, s, "refute_memory", map[string]any{
		"id":    stored[0].ID.String(),
		"claim": "The stub is only for the smoke tests, not the integration ones",
	}); isErr {
		t.Fatal("refute_memory failed")
	}
	list, err := mem.ListOpenRefusals(t.Context(), 10)
	if err != nil || len(list) != 1 || list[0].MemoryID == nil || *list[0].MemoryID != stored[0].ID {
		t.Fatalf("one open refusal: %+v, %v", list, err)
	}

	// The entry keeps serving until an engineer decides.
	found, err := mem.Search(t.Context(), core.User{}, "ledger stub", "", 10)
	if err != nil || len(found) != 1 {
		t.Fatalf("the disputed entry keeps serving: %+v, %v", found, err)
	}

	// A second dispute of the same memory is refused.
	if _, isErr := call(t, s, "refute_memory", map[string]any{"id": stored[0].ID.String(), "claim": "A different reason"}); !isErr {
		t.Error("a second dispute of the same memory must fail")
	}
}
