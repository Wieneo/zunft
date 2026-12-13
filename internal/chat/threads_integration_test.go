package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/agents/agentstest"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// threadsOf makes the chat in the UI on a test's hub.
func threadsOf(h *hub) *Threads {
	log := slog.New(slog.DiscardHandler)
	return &Threads{Store: h.store, Engine: &Engine{Model: h.model, Log: log}, Knowledge: h.know, ContextWindow: 32000, ReasoningEffort: "none", Log: log}
}

// event is one event of an answer's stream.
type event struct {
	Type      string
	Thread    string
	Turn      json.RawMessage
	Text      string
	Running   bool
	Lookup    Lookup
	Message   string
	Forgotten int
}

// ask asks a question as a person and returns the events of the answer, and the status when
// there is no stream.
func askChat(t *testing.T, ctx context.Context, th *Threads, u core.User, thread, question string) ([]event, int) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"thread": thread, "question": question})
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(core.WithUser(ctx, u), http.MethodPost, "/api/chat/ask", strings.NewReader(string(body)))
	th.Ask(w, r)
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		return nil, w.Code
	}
	var events []event
	sc := bufio.NewScanner(w.Body)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("event %s: %v", line, err)
		}
		events = append(events, e)
	}
	return events, w.Code
}

func kinds(events []event) string {
	var out []string
	for _, e := range events {
		k := e.Type
		if e.Type == "lookup" && e.Running {
			k = "lookup…"
		}
		if n := len(out); n > 0 && out[n-1] == k && k == "text" {
			continue
		}
		out = append(out, k)
	}
	return strings.Join(out, " ")
}

// A question is answered with what Zunft looks up for it; the answer says what it rests on and
// what it names that nobody showed the model. The thread keeps it, and a follow-up reads it.
func TestAChat(t *testing.T) {
	h := setup(t)
	th := threadsOf(h)
	lena := h.env.User

	h.model.answers = []string{
		sse("tool_calls", text("Let me read it."), call(0, "z1", "zunft_read_file", `{"repo":"demo","path":"retry.go"}`)),
		sse("stop", text("It retries three times, in `retry.go:3`. "), text("The backoff is in internal/backoff/wait.go.")),
	}
	events, _ := askChat(t, t.Context(), th, lena, "", "How often does  demo retry a failed payment?\n")
	if got, want := kinds(events), "turn text lookup… lookup text done"; got != want {
		t.Fatalf("events: %s, want %s", got, want)
	}
	var lookups []event
	for _, e := range events {
		if e.Type == "lookup" {
			lookups = append(lookups, e)
		}
	}
	if events[0].Thread == "" || !lookups[0].Running || lookups[0].Lookup.Doing != "reading demo: retry.go" || lookups[1].Running || lookups[1].Lookup.Did != "read demo: retry.go" {
		t.Errorf("the turn %q, the lookup %+v, %+v", events[0].Thread, lookups[0], lookups[1])
	}
	var turn Turn
	_ = json.Unmarshal(events[len(events)-1].Turn, &turn)
	if turn.Status != "done" || turn.Basis != "sources" || len(turn.Lookups) != 1 || turn.Lookups[0].Sources[0].Label != "demo: retry.go, lines 1–4" {
		t.Errorf("the turn: %+v", turn)
	}
	// It read retry.go; nobody showed it a backoff file.
	if len(turn.Unchecked) != 1 || turn.Unchecked[0] != "internal/backoff/wait.go" {
		t.Errorf("unchecked: %v", turn.Unchecked)
	}
	if want := "Let me read it.\n\nIt retries three times, in `retry.go:3`. The backoff is in internal/backoff/wait.go."; turn.Answer != want {
		t.Errorf("answer %q, want %q", turn.Answer, want)
	}
	// The model got the chat's instructions and only tools that read, and the calls were a
	// person's: no slot at the gate.
	var sys []struct{ Content string }
	_ = json.Unmarshal(h.model.requests[0]["messages"], &sys)
	if !strings.HasPrefix(sys[0].Content, "You are the chat of Zunft") || !strings.Contains(sys[0].Content, "Lena Hoffmann") ||
		!strings.Contains(sys[0].Content, "## The company's repositories\n\nZunft knows 1. Use these names with the tools.\n- demo\n") {
		t.Errorf("system prompt: %.80q", sys[0].Content)
	}
	if tools := h.model.tools(t, 0); !strings.Contains(tools, "zunft_read_file") || !strings.Contains(tools, "zunft_suggest_case") || strings.Contains(tools, "propose_memory") {
		t.Errorf("tools on offer: %s", tools)
	}
	if c := h.model.callers[0]; c.Label() != "person/chat" || !c.Ungated || string(h.model.requests[0]["reasoning_effort"]) != `"none"` {
		t.Errorf("caller %+v, effort %s", c, h.model.requests[0]["reasoning_effort"])
	}

	// The thread is listed under its first question, and it's hers alone.
	list, err := th.List(t.Context(), lena)
	if err != nil || len(list) != 1 || list[0].Title != "How often does demo retry a failed payment?" {
		t.Fatalf("list: %+v, %v", list, err)
	}
	id := list[0].ID
	if got, _ := th.List(t.Context(), h.jonas); len(got) != 0 {
		t.Errorf("another person's list: %+v", got)
	}
	if _, err := th.Get(t.Context(), h.jonas, id); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("another person read it: %v", err)
	}
	if _, code := askChat(t, t.Context(), th, h.jonas, id.String(), "And me?"); code != http.StatusNotFound {
		t.Errorf("another person asked in it: %d", code)
	}

	// A follow-up: the model reads the thread as it went, and an answer without a lookup of its
	// own rests on what was looked up earlier.
	h.model.answers = []string{sse("stop", text("Yes, three."))}
	events, _ = askChat(t, t.Context(), th, lena, id.String(), "Really three?")
	want := "system | user | assistant zunft_read_file | tool demo at"
	if msgs := join(h.model.messages(t, 2)); !strings.HasPrefix(msgs, want) || !strings.HasSuffix(msgs, "| assistant | user") {
		t.Errorf("the model read %s", msgs)
	}
	_ = json.Unmarshal(events[len(events)-1].Turn, &turn)
	if turn.Basis != "earlier" || len(turn.Unchecked) != 0 {
		t.Errorf("the follow-up: %+v", turn)
	}
	got, err := th.Get(t.Context(), lena, id)
	if err != nil || len(got.Turns) != 2 || got.Turns[0].Basis != "sources" || got.Turns[1].Answer != "Yes, three." {
		t.Errorf("the thread: %+v, %v", got, err)
	}

	// Deleted, it's gone; and old threads go by themselves.
	if err := th.Delete(t.Context(), h.jonas, id); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("another person deleted it: %v", err)
	}
	if err := th.Delete(t.Context(), lena, id); err != nil {
		t.Fatal(err)
	}
	if _, err := th.Get(t.Context(), lena, id); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("after deleting: %v", err)
	}
	h.model.answers = []string{sse("stop", text("Hello."))}
	askChat(t, t.Context(), th, lena, "", "Hello")
	if n, err := h.store.Prune(t.Context(), time.Now().Add(ThreadRetention-time.Hour)); err != nil || n != 0 {
		t.Errorf("pruned too early: %d, %v", n, err)
	}
	if n, err := h.store.Prune(t.Context(), time.Now().Add(ThreadRetention+time.Hour)); err != nil || n != 1 {
		t.Errorf("pruned %d, %v", n, err)
	}
}

// An answer without a lookup is the model's own; one that suggests a case carries the case; one
// the model refuses is kept as failed; and one the person stops is kept as far as it got, and
// the next question reads it.
func TestAChatsOtherEnds(t *testing.T) {
	h := setup(t)
	th := threadsOf(h)
	lena := h.env.User
	last := func(events []event) (turn Turn) {
		t.Helper()
		if len(events) == 0 || events[len(events)-1].Type != "done" {
			t.Fatalf("no done event: %s", kinds(events))
		}
		_ = json.Unmarshal(events[len(events)-1].Turn, &turn)
		return turn
	}

	// An answer from the list of repositories the model is given says so.
	h.model.answers = []string{sse("stop", text("We have one: demo."))}
	if turn := last(func() []event { e, _ := askChat(t, t.Context(), th, lena, "", "Which repositories?"); return e }()); turn.Basis != "list" {
		t.Errorf("an answer from the list: %+v", turn)
	}

	h.model.answers = []string{sse("stop", text("A mutex guards shared state."))}
	if turn := last(func() []event { e, _ := askChat(t, t.Context(), th, lena, "", "What is a mutex?"); return e }()); turn.Basis != "model" || len(turn.Lookups) != 0 {
		t.Errorf("the model's own answer: %+v", turn)
	}

	args, _ := json.Marshal(map[string]string{"repo": "demo", "title": "Retry with backoff", "description": "Wait between tries."})
	h.model.answers = []string{sse("tool_calls", call(0, "z1", "zunft_suggest_case", string(args))), sse("stop", text("Suggested."))}
	events, _ := askChat(t, t.Context(), th, lena, "", "Suggest it.")
	turn := last(events)
	if len(turn.Lookups) != 1 || turn.Lookups[0].Case == nil || turn.Lookups[0].Case.Title != "Retry with backoff" || turn.Lookups[0].Case.RepoID != h.env.Repo.ID || turn.Basis != "model" {
		t.Errorf("the suggestion: %+v", turn)
	}

	h.model.answers = []string{`400 refuses: {"error":{"message":"too long"}}`}
	events, _ = askChat(t, t.Context(), th, lena, "", "Too much.")
	if e := events[len(events)-1]; e.Type != "error" || e.Message != "The model refused: too long" {
		t.Errorf("a refusal: %+v", e)
	}

	// Stopped mid-answer.
	h.model.hanging = make(chan struct{})
	h.model.answers = []string{"hangs after: " + `data: {"choices":[{"index":0,"delta":{"content":"It retries th"}}]}` + "\n\n"}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan []event)
	go func() { e, _ := askChat(t, ctx, th, lena, "", "How often?"); done <- e }()
	<-h.model.hanging
	stop()
	events = <-done
	if got := kinds(events); got != "turn text" {
		t.Errorf("a stopped answer's events: %s", got)
	}
	got, err := th.Get(t.Context(), lena, uuid.MustParse(events[0].Thread))
	if err != nil || len(got.Turns) != 1 || got.Turns[0].Status != "stopped" || got.Turns[0].Answer != "It retries th" {
		t.Fatalf("the stopped turn: %+v, %v", got.Turns, err)
	}
	h.model.answers = []string{sse("stop", text("Three times."))}
	askChat(t, t.Context(), th, lena, events[0].Thread, "Go on.")
	var msgs []struct{ Role, Content string }
	_ = json.Unmarshal(h.model.requests[len(h.model.requests)-1]["messages"], &msgs)
	if len(msgs) != 4 || msgs[2].Role != "assistant" || msgs[2].Content != "It retries th\n\n(The answer ended here.)" {
		t.Errorf("after a stopped answer the model read %+v", msgs)
	}

	// While a thread answers, it takes no second question; a turn whose server stopped marking
	// it alive counts as broken off, and the thread takes questions again.
	running, err := h.store.q.InsertChatTurn(t.Context(), dbq.InsertChatTurnParams{ThreadID: got.ID, Question: "Still there?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, code := askChat(t, t.Context(), th, lena, got.ID.String(), "And?"); code != http.StatusConflict {
		t.Errorf("a second question while answering: %d", code)
	}
	if _, err := h.env.Pool.Exec(t.Context(), "UPDATE chat_turns SET seen_at = now() - interval '1 minute' WHERE id = $1", running.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = th.Get(t.Context(), lena, got.ID); got.Turns[len(got.Turns)-1].Status != "failed" {
		t.Errorf("a turn left running: %+v", got.Turns[len(got.Turns)-1])
	}
	h.model.answers = []string{sse("stop", text("Here again."))}
	if events, code := askChat(t, t.Context(), th, lena, got.ID.String(), "Again?"); code != http.StatusOK || events[len(events)-1].Type != "done" {
		t.Errorf("after a broken-off turn: %d, %s", code, kinds(events))
	}
	if _, code := askChat(t, t.Context(), th, lena, "", " "); code != http.StatusUnprocessableEntity {
		t.Errorf("an empty question: %d", code)
	}
}

// The model's thinking is shown as it comes and kept with the answer, a paragraph for each
// stretch of it; an answer whose lookups all came back empty says that Zunft looked and found
// nothing.
func TestAChatsThinkingAndNothingFound(t *testing.T) {
	h := setup(t)
	th := threadsOf(h)
	think := func(s string) map[string]any { return map[string]any{"reasoning_content": s} }
	h.model.answers = []string{
		sse("tool_calls", think("Search "), think("the code."), call(0, "z1", "zunft_search_code", `{"pattern":"nowhere to be found"}`)),
		sse("stop", think("Nothing. "), text("I found nothing about it.")),
	}
	events, _ := askChat(t, t.Context(), th, h.env.User, "", "Where is the thing?")
	var thought strings.Builder
	for _, e := range events {
		if e.Type == "thinking" {
			thought.WriteString(e.Text)
		}
	}
	if thought.String() != "Search the code.\n\nNothing. " {
		t.Errorf("thinking streamed: %q", thought.String())
	}
	var turn Turn
	_ = json.Unmarshal(events[len(events)-1].Turn, &turn)
	if turn.Thinking != "Search the code.\n\nNothing. " || turn.Basis != "nothing" || turn.Answer != "I found nothing about it." {
		t.Errorf("the turn: thinking %q, basis %s, answer %q", turn.Thinking, turn.Basis, turn.Answer)
	}
	// The lookup knows where it came in the thinking.
	if len(turn.Lookups) != 1 || turn.Lookups[0].At != len("Search the code.") {
		t.Errorf("the lookup's place: %+v", turn.Lookups)
	}
}

// The repositories are listed without words, and when words find nothing; code is searched in
// all of them at once, by file name if asked, and a repository that can't be searched doesn't
// stop the others.
func TestAcrossRepositories(t *testing.T) {
	h := setup(t)
	ledger := agentstest.GitRepo(t)
	if err := os.WriteFile(filepath.Join(ledger, "go.mod"), []byte("module example.com/ledger\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "module"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = ledger
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if _, err := h.env.Runs.AddRepo(t.Context(), h.env.User, runs.RepoInput{Name: "ledger", Remote: ledger}); err != nil {
		t.Fatal(err)
	}
	// One that can't be cloned: its remote is gone.
	gone := agentstest.GitRepo(t)
	if _, err := h.env.Runs.AddRepo(t.Context(), h.env.User, runs.RepoInput{Name: "gone", Remote: gone}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	tools := map[string]Tool{}
	for _, tl := range h.know.Tools(t.Context(), false) {
		tools[tl.Name] = tl
	}
	use := func(name, args string) Found {
		t.Helper()
		f, err := tools[name].Run(t.Context(), h.env.User, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s %s: %v", name, args, err)
		}
		return f
	}
	if f := use("zunft_search_repos", `{}`); f.Text != "The company's 3 repositories:\n- demo\n- gone\n- ledger\n" || len(f.Sources) != 3 {
		t.Errorf("all repositories: %q, %d sources", f.Text, len(f.Sources))
	}
	if f := use("zunft_search_repos", `{"query":"quantum widgets"}`); !strings.HasPrefix(f.Text, "No repository's summary matches “quantum widgets”. These are all of them:\n- demo\n") {
		t.Errorf("words that find nothing: %q", f.Text)
	}
	f := use("zunft_search_code", `{"pattern":"^module ","files":"go.mod"}`)
	if !strings.Contains(f.Text, "ledger at ") || !strings.Contains(f.Text, "  go.mod:1: module example.com/ledger\n") ||
		strings.Contains(f.Text, "demo") || !strings.Contains(f.Text, "(1 of 3 repositories couldn't be searched.)") {
		t.Errorf("across repositories: %q", f.Text)
	}
	if len(f.Sources) != 1 || f.Sources[0].Label != "ledger: 1 line" {
		t.Errorf("sources: %+v", f.Sources)
	}
	if f := use("zunft_search_code", `{"pattern":"retryPayment"}`); !strings.Contains(f.Text, "demo at ") || !strings.Contains(f.Text, "retry.go:4:") {
		t.Errorf("all files of all repositories: %q", f.Text)
	}
	if f := use("zunft_search_code", `{"pattern":"nowhere to be found","files":"go.mod"}`); f.Text != "No line in the 2 repositories matches “nowhere to be found” in files named go.mod. Try another word, or other files." {
		t.Errorf("nothing anywhere: %q", f.Text)
	}
	if _, err := tools["zunft_search_code"].Run(t.Context(), h.env.User, json.RawMessage(`{"pattern":" "}`)); err == nil {
		t.Error("an empty pattern was searched for")
	}
	// A name with an organisation in front of it that the repository doesn't have.
	if f := use("zunft_list_files", `{"repo":"example-org/ledger"}`); !strings.Contains(f.Text, "go.mod") {
		t.Errorf("a guessed organisation: %q", f.Text)
	}
	list := h.know.RepoList(t.Context())
	if !strings.Contains(list, "Zunft knows 3.") || !strings.Contains(list, "- ledger\n") {
		t.Errorf("the list for the prompt: %q", list)
	}
}
