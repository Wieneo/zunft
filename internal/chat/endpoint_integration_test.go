package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/agents/agentstest"
	"zunft/internal/coderead"
	"zunft/internal/core"
	"zunft/internal/llm"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/repocache"
)

// proxy is the model proxy of a test: the scripted model, and a record of the calls that passed
// through as they were.
type proxy struct {
	*scripted
	plain []map[string]json.RawMessage
}

func (p *proxy) ChatModel() string { return "qwen" }

func (p *proxy) Chat(w http.ResponseWriter, r *http.Request, _ llm.Caller) {
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.plain = append(p.plain, body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"plain"}}]}`))
}

// hub is a Zunft with a person, her token, her repository with a file in it, and a note in her
// memory.
type hub struct {
	env    *agentstest.Env
	model  *proxy
	store  *Store
	know   *Knowledge
	url    string
	lena   string // her token
	jonas  core.User
	jonasT string
}

func setup(t *testing.T) *hub {
	t.Helper()
	env := agentstest.Setup(t, 1000)
	log := slog.New(slog.DiscardHandler)
	c := core.New(env.Pool, log)
	// A file in the repository, which the tools read from a clone of it.
	remote := env.Repo.Remote
	if err := os.WriteFile(filepath.Join(remote, "retry.go"), []byte("package billing\n\n// Retries a failed payment three times.\nfunc retryPayment() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "retry"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = remote
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	mem := memory.New(env.Pool, memorytest.New(), time.Hour, memory.DefaultMinScore, log)
	if _, err := mem.Propose(t.Context(), core.UserActor(env.User), &env.User, memory.ProposeInput{
		Text: "billing-api retries failed payments three times", Scope: memory.Personal, Source: "test",
	}); err != nil {
		t.Fatal(err)
	}
	h := &hub{env: env, model: &proxy{scripted: &scripted{}}, store: NewStore(env.Pool)}
	h.know = &Knowledge{
		Memory: mem, Repos: env.Runs, Summaries: env.Indexer, Cases: h.store, BaseURL: "https://zunft.example.com",
		Code: &coderead.Local{Cache: repocache.New(t.TempDir(), nil, time.Hour), Repo: func(ctx context.Context, id uuid.UUID) (repocache.Repo, error) {
			r, err := env.Runs.Repo(ctx, id)
			return repocache.Repo{ID: r.ID, Remote: r.Remote, DefaultBranch: r.DefaultBranch}, err
		}},
	}
	e := &Endpoint{Core: c, Proxy: h.model, Engine: &Engine{Model: h.model, Log: log}, Knowledge: h.know, Store: h.store, Log: log}
	srv := httptest.NewServer(e.Handler())
	t.Cleanup(srv.Close)
	h.url = srv.URL
	var err error
	if _, h.lena, err = c.CreateToken(t.Context(), env.User, "OpenCode", 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if h.jonas, err = c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "jonas", DisplayName: "Jonas"}); err != nil {
		t.Fatal(err)
	}
	if _, h.jonasT, err = c.CreateToken(t.Context(), h.jonas, "OpenCode", 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	return h
}

// got is what a harness makes of a streamed answer.
type got struct {
	status    int
	content   string
	thinking  string
	calls     []ToolCall
	finish    string
	usage     *Usage
	done      bool
	errorText string
}

// ask posts a chat call as a harness does and reads the answer, streamed or not.
func (h *hub) ask(t *testing.T, token string, body map[string]any) got {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, h.url+"/v1/chat/completions", strings.NewReader(string(raw)))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	g := got{status: res.StatusCode}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		var whole struct {
			Choices []struct {
				Message struct {
					Content   string
					ToolCalls []struct {
						ID       string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
				FinishReason string `json:"finish_reason"`
			}
			Usage *Usage
			Error struct{ Message string }
		}
		b, _ := io.ReadAll(res.Body)
		if err := json.Unmarshal(b, &whole); err != nil {
			t.Fatalf("answer %d: %s", res.StatusCode, b)
		}
		g.errorText, g.usage = whole.Error.Message, whole.Usage
		if len(whole.Choices) > 0 {
			g.content, g.finish = whole.Choices[0].Message.Content, whole.Choices[0].FinishReason
			for _, c := range whole.Choices[0].Message.ToolCalls {
				g.calls = append(g.calls, ToolCall{ID: c.ID, Name: c.Function.Name, Args: c.Function.Arguments})
			}
		}
		return g
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		if line == "[DONE]" {
			g.done = true
			continue
		}
		var c struct {
			Choices []struct {
				Delta struct {
					Role             string
					Content          string
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    int
						ID       string
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
				FinishReason string `json:"finish_reason"`
			}
			Usage *Usage
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("chunk %s: %v", line, err)
		}
		if c.Usage != nil {
			g.usage = c.Usage
		}
		for _, ch := range c.Choices {
			g.content += ch.Delta.Content
			g.thinking += ch.Delta.ReasoningContent
			for _, tc := range ch.Delta.ToolCalls {
				for len(g.calls) <= tc.Index {
					g.calls = append(g.calls, ToolCall{})
				}
				if tc.ID != "" {
					g.calls[tc.Index].ID = tc.ID
				}
				g.calls[tc.Index].Name += tc.Function.Name
				g.calls[tc.Index].Args += tc.Function.Arguments
			}
			if ch.FinishReason != "" {
				g.finish = ch.FinishReason
			}
		}
	}
	return g
}

var viewTool = []any{map[string]any{"type": "function", "function": map[string]any{"name": "view", "parameters": map[string]any{"type": "object"}}}}

// A harness that asks for the model "zunft" has Zunft's tools with it: the model looks something
// up, the harness sees one answer with a line for it, and when the conversation comes back, the
// model has what it looked up.
func TestAHarnessConversation(t *testing.T) {
	h := setup(t)
	h.model.answers = []string{
		sse("tool_calls", map[string]any{"reasoning_content": "The memory may know. "}, call(0, "z1", "zunft_search_memory", `{"query":"retries failed payments"}`)),
		sse("tool_calls", text("It retries three times. Let me check the code."), call(0, "v1", "view", `{"path":"retry.go"}`)),
	}
	question := []any{
		map[string]any{"role": "system", "content": "You are a coding agent."},
		map[string]any{"role": "user", "content": "How often does billing retry?"},
	}
	first := h.ask(t, h.lena, map[string]any{
		"model": "zunft", "stream": true, "stream_options": map[string]any{"include_usage": true}, "tools": viewTool, "messages": question,
	})

	line := regexp.MustCompile(`^> Zunft searched the team's memory for “retries failed payments”\. \(ref (z[a-z2-7]{12})\)\n\nIt retries three times\. Let me check the code\.$`)
	if first.status != 200 || !line.MatchString(first.content) || !first.done || first.finish != "tool_calls" {
		t.Fatalf("the answer: %d %q, done %v, finish %s", first.status, first.content, first.done, first.finish)
	}
	if want := "The memory may know. Zunft is searching the team's memory for “retries failed payments”…\n"; first.thinking != want {
		t.Errorf("thinking: %q, want %q", first.thinking, want)
	}
	if len(first.calls) != 1 || first.calls[0] != (ToolCall{ID: "v1", Name: "view", Args: `{"path":"retry.go"}`}) {
		t.Errorf("the harness's calls: %+v", first.calls)
	}
	if first.usage == nil || first.usage.CompletionTokens != 14 {
		t.Errorf("usage: %+v", first.usage)
	}
	// The model was offered the harness's tool and Zunft's, and got the note from her memory.
	if tools := h.model.tools(t, 0); !strings.HasPrefix(tools, "view zunft_") || !strings.Contains(tools, "zunft_suggest_case") || !strings.Contains(tools, "zunft_propose_memory") {
		t.Errorf("tools on offer: %s", tools)
	}
	if msgs := h.model.messages(t, 1); len(msgs) != 4 || !strings.Contains(msgs[3], "billing-api retries failed payments three times") {
		t.Errorf("second call: %s", join(msgs))
	}

	// The harness ran its tool and sends the conversation as it knows it.
	conversation := append(question,
		map[string]any{"role": "assistant", "content": first.content, "tool_calls": []any{map[string]any{
			"id": "v1", "type": "function", "function": map[string]any{"name": "view", "arguments": `{"path":"retry.go"}`},
		}}},
		map[string]any{"role": "tool", "tool_call_id": "v1", "content": "func retryPayment() {}"},
	)
	h.model.answers = []string{sse("stop", text("Three times, in retry.go."))}
	second := h.ask(t, h.lena, map[string]any{"model": "zunft", "stream": true, "tools": viewTool, "messages": conversation})
	if second.content != "Three times, in retry.go." || second.usage != nil {
		t.Errorf("second answer: %q, usage %+v", second.content, second.usage)
	}
	want := "system | user | assistant zunft_search_memory | tool - billing-api retries failed payments three times (personal)\n | assistant view | tool func retryPayment() {}"
	if msgs := join(h.model.messages(t, 2)); msgs != want {
		t.Errorf("the model read\n %s\nwant\n %s", msgs, want)
	}
	// It reads its own words, without the line Zunft added for people.
	var sent []struct{ Content string }
	_ = json.Unmarshal(h.model.requests[2]["messages"], &sent)
	if sent[4].Content != "It retries three times. Let me check the code." {
		t.Errorf("the model's answer as it reads it again: %q", sent[4].Content)
	}

	// A side call of the harness (no tools: a title, a summary) passes through as it is, with the
	// rounds in it; so does a call for the internal model by its own name.
	h.ask(t, h.lena, map[string]any{"model": "zunft", "messages": conversation})
	h.ask(t, h.lena, map[string]any{"model": "qwen", "tools": viewTool, "messages": question})
	if len(h.model.plain) != 2 || len(h.model.requests) != 3 {
		t.Fatalf("%d calls passed through, %d went through the loop", len(h.model.plain), len(h.model.requests))
	}
	var passed []struct{ Role string }
	_ = json.Unmarshal(h.model.plain[0]["messages"], &passed)
	if len(passed) != 6 || h.model.plain[0]["tools"] != nil {
		t.Errorf("the side call: %d messages, tools %s", len(passed), h.model.plain[0]["tools"])
	}

	// Another person's token doesn't get these rounds: the answer keeps its text, without the line.
	h.model.answers = []string{sse("stop", text("Hm."))}
	h.ask(t, h.jonasT, map[string]any{"model": "zunft", "stream": true, "tools": viewTool, "messages": conversation})
	if msgs := join(h.model.messages(t, 3)); msgs != "system | user | assistant view | tool func retryPayment() {}" {
		t.Errorf("for another person the model read %s", msgs)
	}
	_ = json.Unmarshal(h.model.requests[3]["messages"], &sent)
	if sent[2].Content != "It retries three times. Let me check the code." {
		t.Errorf("without the line: %q", sent[2].Content)
	}

	// Old rounds go.
	if n, err := h.store.Prune(t.Context(), time.Now().Add(Retention+time.Minute)); err != nil || n != 1 {
		t.Errorf("pruned %d, %v", n, err)
	}
}

// The model suggests a case: the person gets a link in the answer, nothing is opened, and the
// suggestion is hers alone.
func TestSuggestACase(t *testing.T) {
	h := setup(t)
	args, _ := json.Marshal(map[string]string{"repo": "demo", "title": "Retry with  backoff", "description": "Payments are retried at once. Wait between tries."})
	h.model.answers = []string{
		sse("tool_calls", call(0, "z1", "zunft_suggest_case", string(args))),
		sse("stop", text("I suggested it.")),
	}
	a := h.ask(t, h.lena, map[string]any{"model": "zunft", "tools": viewTool, "messages": []any{map[string]any{"role": "user", "content": "Suggest it."}}})
	m := regexp.MustCompile(`^> Zunft suggested the case “Retry with backoff” \(open it: https://zunft\.example\.com/work\?suggestion=([0-9a-f-]{36})\)\. \(ref z[a-z2-7]{12}\)\n\nI suggested it\.$`).FindStringSubmatch(a.content)
	if a.status != 200 || m == nil || a.finish != "stop" || a.usage == nil {
		t.Fatalf("the answer: %d %q %s", a.status, a.content, a.finish)
	}
	if msgs := h.model.messages(t, 1); !strings.Contains(msgs[len(msgs)-1], "Suggested, not opened") || !strings.Contains(msgs[len(msgs)-1], m[1]) {
		t.Errorf("the model was told: %s", msgs[len(msgs)-1])
	}
	id := uuid.MustParse(m[1])
	sc, err := h.store.Suggestion(t.Context(), h.env.User, id)
	if err != nil || sc.Repo != "demo" || sc.RepoID != h.env.Repo.ID || sc.Title != "Retry with backoff" || !strings.HasPrefix(sc.Description, "Payments are retried") {
		t.Errorf("the suggestion: %+v, %v", sc, err)
	}
	if _, err := h.store.Suggestion(t.Context(), h.jonas, id); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("another person read it: %v", err)
	}
	// No case was opened.
	var cases int
	if err := h.env.Pool.QueryRow(t.Context(), "SELECT count(*) FROM cases").Scan(&cases); err != nil || cases != 0 {
		t.Errorf("%d cases, %v", cases, err)
	}
}

// The tools read the repository's code from its clone, and say what a model can do next.
func TestCodeTools(t *testing.T) {
	h := setup(t)
	tools := map[string]Tool{}
	for _, tl := range h.know.Tools(t.Context(), false) {
		tools[tl.Name] = tl
	}
	if _, ok := tools["zunft_propose_memory"]; ok {
		t.Error("the chat that only reads was offered a tool that writes")
	}
	use := func(name, args string) string {
		t.Helper()
		f, err := tools[name].Run(t.Context(), h.env.User, json.RawMessage(args))
		if err != nil {
			return "refused: " + err.Error()
		}
		return f.Text
	}
	if got := use("zunft_list_files", `{"repo":"demo"}`); !strings.Contains(got, "directory /:\nretry.go\n") {
		t.Errorf("list: %q", got)
	}
	if got := use("zunft_read_file", `{"repo":"demo","path":"retry.go","from":3}`); !strings.Contains(got, "retry.go, lines 3 to 4 of 4:\n3\t// Retries a failed payment three times.\n4\tfunc retryPayment() {}\n") {
		t.Errorf("read: %q", got)
	}
	if got := use("zunft_search_code", `{"repo":"demo","pattern":"retrypayment"}`); !strings.Contains(got, "retry.go:4: func retryPayment() {}") {
		t.Errorf("search: %q", got)
	}
	if got := use("zunft_read_file", `{"repo":"nope","path":"a"}`); !strings.Contains(got, "refused: No repository named nope") {
		t.Errorf("unknown repository: %q", got)
	}
	if got := use("zunft_read_file", `"{\"repo\":\"demo\",\"path\":\"retry.go\",\"description\":\"reading\"}"`); !strings.Contains(got, "lines 1 to 4") {
		t.Errorf("arguments as a string, with one the tool doesn't know: %q", got)
	}
	doing, did := tools["zunft_read_file"].phrase(json.RawMessage(`{"repo":"demo","path":"retry.go"}`))
	if doing != "reading demo: retry.go" || did != "read demo: retry.go" {
		t.Errorf("phrases: %q, %q", doing, did)
	}
}

// Without a token, nothing; with one, the two models.
func TestEndpointAccess(t *testing.T) {
	h := setup(t)
	if a := h.ask(t, "zft_wrong", map[string]any{"model": "zunft", "messages": []any{}}); a.status != 401 || !strings.Contains(a.errorText, "personal token") {
		t.Errorf("a wrong token: %d %s", a.status, a.errorText)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, h.url+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+h.lena)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), `"id":"zunft"`) || !strings.Contains(string(b), `"id":"qwen"`) {
		t.Errorf("models: %s", b)
	}
	// What the model refuses reaches the harness as the model said it.
	h.model.answers = []string{`400 refuses: {"error":{"message":"too long"}}`}
	if a := h.ask(t, h.lena, map[string]any{"model": "zunft", "stream": true, "tools": viewTool, "messages": []any{map[string]any{"role": "user", "content": "Hi"}}}); a.status != 400 || a.errorText != "too long" {
		t.Errorf("a refusal: %d %q", a.status, a.errorText)
	}
}
