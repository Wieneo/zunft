package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/llm"
)

// scripted is a model that answers each call with the next answer of a script, and keeps what it
// was asked.
type scripted struct {
	answers  []string
	requests []map[string]json.RawMessage
	callers  []llm.Caller
	// hanging is closed when an answer that never ends has written what it has.
	hanging chan struct{}
}

func (m *scripted) Serve(ctx context.Context, caller llm.Caller, request []byte, w http.ResponseWriter) error {
	var req map[string]json.RawMessage
	if err := json.Unmarshal(request, &req); err != nil {
		return err
	}
	m.requests = append(m.requests, req)
	m.callers = append(m.callers, caller)
	if len(m.answers) == 0 {
		return errors.New("the script has no answer left")
	}
	next := m.answers[0]
	m.answers = m.answers[1:]
	// An answer that never ends: what there is of it, then nothing until the caller gives up.
	if part, ok := strings.CutPrefix(next, "hangs after: "); ok {
		_, _ = w.Write([]byte(part))
		if m.hanging != nil {
			close(m.hanging)
		}
		<-ctx.Done()
		return ctx.Err()
	}
	if status, body, ok := strings.Cut(next, " refuses: "); ok {
		var code int
		fmt.Sscan(status, &code)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream")
	// In small pieces, as a network delivers it.
	for len(next) > 0 {
		n := min(len(next), 37)
		_, _ = w.Write([]byte(next[:n]))
		next = next[n:]
	}
	return nil
}

// messages are the roles of the messages a call carried, with a tool call's name or a result's
// start, to read a conversation at a glance.
func (m *scripted) messages(t *testing.T, call int) []string {
	t.Helper()
	var msgs []struct {
		Role      string `json:"role"`
		Content   any    `json:"content"`
		ToolCalls []struct {
			Function struct{ Name string } `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(m.requests[call]["messages"], &msgs); err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(msgs))
	for i, msg := range msgs {
		out[i] = msg.Role
		for _, c := range msg.ToolCalls {
			out[i] += " " + c.Function.Name
		}
		if msg.Role == "tool" {
			out[i] += " " + fmt.Sprint(msg.Content)
		}
	}
	return out
}

// tools are the names of the tools a call offered the model.
func (m *scripted) tools(t *testing.T, call int) string {
	t.Helper()
	var tools []struct {
		Function struct{ Name string } `json:"function"`
	}
	if raw := m.requests[call]["tools"]; raw != nil {
		if err := json.Unmarshal(raw, &tools); err != nil {
			t.Fatal(err)
		}
	}
	names := make([]string, len(tools))
	for i, tl := range tools {
		names[i] = tl.Function.Name
	}
	return strings.Join(names, " ")
}

// sse builds a streamed answer from deltas, with the usage at its end.
func sse(finish string, deltas ...map[string]any) string {
	var b strings.Builder
	for _, d := range deltas {
		raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": d}}})
		fmt.Fprintf(&b, "data: %s\n\n", raw)
	}
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}})
	fmt.Fprintf(&b, "data: %s\n\n", raw)
	b.WriteString(`data: {"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":7}}` + "\n\ndata: [DONE]\n\n")
	return b.String()
}

func text(s string) map[string]any { return map[string]any{"content": s} }

// call is a tool call's first piece: its id and name, with arguments or their start.
func call(index int, id, name, args string) map[string]any {
	return map[string]any{"tool_calls": []any{map[string]any{
		"index": index, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args},
	}}}
}

// more is a later piece of a tool call's arguments.
func more(index int, args string) map[string]any {
	return map[string]any{"tool_calls": []any{map[string]any{"index": index, "function": map[string]any{"arguments": args}}}}
}

// seen records what a sink is told, in order.
type seen struct{ log []string }

func (s *seen) Reasoning(t string) { s.log = append(s.log, "think:"+t) }
func (s *seen) Text(t string)      { s.log = append(s.log, "text:"+t) }
func (s *seen) CallDelta(i int, id, name, args string) {
	s.log = append(s.log, fmt.Sprintf("call %d %s %s %s", i, id, name, args))
}
func (s *seen) ToolStart(u *ToolUse) { s.log = append(s.log, "start:"+u.Doing) }
func (s *seen) ToolEnd(u *ToolUse)   { s.log = append(s.log, "end:"+u.Did) }

type echoArgs struct {
	Word string `json:"word" jsonschema:"What to echo"`
}

// echo is one of Zunft's tools for the tests: it says the word back, refuses "no", and breaks on
// "boom".
func echo() Tool {
	return newTool("echo", "Says a word back.", [2]string{"echoing", "echoed"},
		func(in echoArgs) string { return quote(in.Word) },
		func(_ context.Context, u core.User, in echoArgs) (Found, error) {
			switch in.Word {
			case "no":
				return Found{}, core.Invalid("Not that word.")
			case "boom":
				return Found{}, errors.New("the database is on fire")
			}
			return Found{Text: in.Word + " for " + u.DisplayName, Sources: []ChatSource{{Kind: "memory", Label: in.Word}}}, nil
		})
}

func request(messages string, tools ...string) map[string]json.RawMessage {
	body := map[string]json.RawMessage{"model": json.RawMessage(`"zunft"`), "messages": json.RawMessage(messages), "temperature": json.RawMessage("0.2")}
	if len(tools) > 0 {
		defs := make([]any, len(tools))
		for i, name := range tools {
			defs[i] = map[string]any{"type": "function", "function": map[string]any{"name": name, "parameters": map[string]any{"type": "object"}}}
		}
		body["tools"], _ = json.Marshal(defs)
	}
	return body
}

func run(t *testing.T, m *scripted, body map[string]json.RawMessage) (Result, *seen) {
	t.Helper()
	return runWith(t, m, body, 0)
}

// runWith is run with the engine's LookupRounds set to rounds; 0 uses the default.
func runWith(t *testing.T, m *scripted, body map[string]json.RawMessage, rounds int) (Result, *seen) {
	t.Helper()
	e := &Engine{Model: m, Log: slog.New(slog.DiscardHandler), LookupRounds: rounds}
	s := &seen{}
	res, err := e.Run(t.Context(), Request{
		User: core.User{DisplayName: "Lena"}, Caller: llm.Caller{Kind: "person", Name: "harness", Ungated: true},
		Body: body, Tools: []Tool{echo()}, Instructions: "Zunft's tools read what the company knows.",
	}, s)
	if err != nil {
		t.Fatal(err)
	}
	return res, s
}

func join(s []string) string { return strings.Join(s, " | ") }

// The model looks something up with one of Zunft's tools and then answers: the caller sees one
// answer, and the model's second call has the tool's result.
func TestZunftRunsItsToolsBetweenModelCalls(t *testing.T) {
	m := &scripted{answers: []string{
		sse("tool_calls", text("Let me look."), call(0, "c1", "zunft_echo", `{"wo`), more(0, `rd":"retry"}`)),
		sse("stop", text("It says "), text("retry.")),
	}}
	res, s := run(t, m, request(`[{"role":"system","content":"You are a coding agent."},{"role":"user","content":"What does it say?"}]`, "view"))

	if got, want := join(s.log), `text:Let me look. | start:echoing “retry” | end:echoed “retry” | text:It says  | text:retry.`; got != want {
		t.Errorf("the caller saw\n %s\nwant\n %s", got, want)
	}
	// Both calls offer the caller's tool and Zunft's; the second carries the first answer and
	// the tool's result, which is the person's.
	if got := m.tools(t, 0) + " / " + m.tools(t, 1); got != "view zunft_echo / view zunft_echo" {
		t.Errorf("tools on offer: %s", got)
	}
	if got, want := join(m.messages(t, 1)), "system | user | assistant zunft_echo | tool retry for Lena"; got != want {
		t.Errorf("second call's conversation: %s, want %s", got, want)
	}
	// The instructions are at the end of the system prompt, and what the caller set passes through.
	var sys []struct{ Content string }
	_ = json.Unmarshal(m.requests[0]["messages"], &sys)
	if sys[0].Content != "You are a coding agent.\n\nZunft's tools read what the company knows." {
		t.Errorf("system prompt: %q", sys[0].Content)
	}
	if string(m.requests[1]["temperature"]) != "0.2" || string(m.requests[1]["stream"]) != "true" {
		t.Errorf("request fields: temperature %s, stream %s", m.requests[1]["temperature"], m.requests[1]["stream"])
	}
	if m.callers[0].Name != "harness" || !m.callers[0].Ungated {
		t.Errorf("caller: %+v", m.callers[0])
	}
	// What the call added to the conversation: both answers and the result between them.
	if len(res.Messages) != 3 || res.Finish != "stop" || len(res.Uses) != 1 || res.Uses[0].Sources[0].Label != "retry" {
		t.Errorf("result: %d messages, finish %s, uses %+v", len(res.Messages), res.Finish, res.Uses)
	}
	if res.Usage.PromptTokens != 100 || res.Usage.CompletionTokens != 14 {
		t.Errorf("usage: %+v", res.Usage)
	}
}

// A call of one of the caller's tools goes back to the caller piece by piece, numbered among
// the caller's calls; Zunft's call in the same answer is run first and kept for the model.
func TestTheCallersToolsGoBackToTheCaller(t *testing.T) {
	m := &scripted{answers: []string{
		sse("tool_calls", call(0, "c1", "zunft_echo", `{"word":"retry"}`), call(1, "c2", "view", `{"path":`), more(1, `"a.go"}`)),
	}}
	res, s := run(t, m, request(`[{"role":"user","content":"Look and read."}]`, "view"))

	if got, want := join(s.log), `call 0 c2 view {"path": | call 0   "a.go"} | start:echoing “retry” | end:echoed “retry”`; got != want {
		t.Errorf("the caller saw\n %s\nwant\n %s", got, want)
	}
	if len(m.requests) != 1 || res.Finish != "tool_calls" || len(res.Messages) != 2 {
		t.Errorf("%d model calls, finish %s, %d messages", len(m.requests), res.Finish, len(res.Messages))
	}
	// Without a system prompt of the caller's, the instructions are one.
	if got := join(m.messages(t, 0)); got != "system | user" {
		t.Errorf("conversation: %s", got)
	}
}

// A tool of the caller's that has the name of one of Zunft's is the caller's.
func TestTheCallersToolWinsItsName(t *testing.T) {
	m := &scripted{answers: []string{sse("tool_calls", call(0, "c1", "zunft_echo", `{"word":"x"}`))}}
	res, s := run(t, m, request(`[{"role":"user","content":"Go."}]`, "zunft_echo"))
	if got := join(s.log); got != `call 0 c1 zunft_echo {"word":"x"}` || len(res.Uses) != 0 || m.tools(t, 0) != "zunft_echo" {
		t.Errorf("saw %s, uses %d, tools %s", got, len(res.Uses), m.tools(t, 0))
	}
}

// A refusal reaches the model in the tool's words; a tool that breaks tells it only that the
// lookup failed. Neither ends the call.
func TestAToolThatFailsAnswersTheModel(t *testing.T) {
	m := &scripted{answers: []string{
		sse("tool_calls", call(0, "c1", "zunft_echo", `{"word":"no"}`), call(1, "c2", "zunft_echo", `{"word":"boom"}`), call(2, "c3", "zunft_echo", `not json`)),
		sse("stop", text("I couldn't.")),
	}}
	res, _ := run(t, m, request(`[{"role":"user","content":"Try."}]`))
	got := m.messages(t, 1)
	if len(got) != 6 || !strings.HasSuffix(got[3], "Not that word.") || !strings.Contains(got[4], "failed on Zunft's side") || !strings.Contains(got[5], "aren't the JSON object") {
		t.Errorf("results: %s", join(got))
	}
	if strings.Contains(join(got), "on fire") || !res.Uses[0].Failed || !res.Uses[1].Failed {
		t.Errorf("a broken tool's error reached the model, or a failure isn't marked: %s", join(got))
	}
}

// A model that keeps asking past the last lookup round: the first call past it is denied with
// the redirect to answer, the next gets an explicit instruction to do so, and one after that
// has its answer closed for it.
func TestTheRoundsEnd(t *testing.T) {
	const rounds = 2
	m := &scripted{}
	for range 4 { // two lookups, the denied call past them, and one call after the denial
		m.answers = append(m.answers, sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"again"}`)))
	}
	res, s := runWith(t, m, request(`[{"role":"user","content":"Loop."}]`), rounds)
	if len(m.requests) != 4 || len(res.Uses) != rounds {
		t.Fatalf("%d model calls, %d tool runs", len(m.requests), len(res.Uses))
	}
	if m.tools(t, rounds-1) != "zunft_echo" || m.tools(t, rounds) != "" {
		t.Errorf("tools in the last rounds: %q, %q", m.tools(t, rounds-1), m.tools(t, rounds))
	}
	// The denial reached the model in the call after the last round, and the explicit
	// instruction to answer in the one after that.
	if got := join(m.messages(t, rounds+1)); !strings.Contains(got, lookedUpEnough) {
		t.Errorf("the denial past the last round didn't reach the model: %s", got)
	}
	var raw []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(m.requests[rounds+1]["messages"], &raw); err != nil {
		t.Fatal(err)
	}
	nudge := raw[len(raw)-1]
	if nudge.Role != "user" || !strings.Contains(nudge.Content, "the lookups for this answer are used up") {
		t.Errorf("the instruction to answer isn't the last word: %+v", nudge)
	}
	last := s.log[len(s.log)-1]
	if !strings.HasPrefix(last, "text:I stopped looking things up") || res.Finish != "stop" {
		t.Errorf("the end: %s, finish %s", last, res.Finish)
	}
	var final struct{ Role, Content string }
	_ = json.Unmarshal(res.Messages[len(res.Messages)-1], &final)
	if final.Role != "assistant" || final.Content == "" {
		t.Errorf("the conversation doesn't end on an answer: %+v", final)
	}
}

// A model that guesses tool names instead of answering past the last round is closed for it
// like one that keeps calling tools that exist.
func TestTheRoundsEndOnSpeculativeNames(t *testing.T) {
	const rounds = 2
	m := &scripted{answers: []string{
		sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"ok"}`)),
		sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"ok"}`)),
		sse("tool_calls", call(0, "c", "zunft_zen", `{}`)), // past the last round, a name there isn't
		sse("tool_calls", call(0, "c", "zunft_zom", `{}`)), // guesses again: closed
	}}
	res, s := runWith(t, m, request(`[{"role":"user","content":"Loop."}]`), rounds)
	if len(res.Uses) != rounds || len(m.requests) != 4 || res.Finish != "stop" {
		t.Fatalf("%d tool runs, %d model calls, finish %s", len(res.Uses), len(m.requests), res.Finish)
	}
	last := s.log[len(s.log)-1]
	if !strings.HasPrefix(last, "text:I stopped looking things up") {
		t.Errorf("the end: %s", last)
	}
}

// A model that answers after the denial ends the call on its own partial one, with the question
// whose answer would let it finish: the engine doesn't close the answer for it.
func TestTheRoundsEndOnTheModel(t *testing.T) {
	const rounds = 2
	m := &scripted{answers: []string{
		sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"found"}`)),
		sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"again"}`)),
		sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"denied"}`)),
		sse("stop", text("Best answer I can give from what I found. Not checked: the file. Read internals/file.go and I'll finish.")),
	}}
	res, s := runWith(t, m, request(`[{"role":"user","content":"Check it."}]`), rounds)
	if len(res.Uses) != rounds || len(m.requests) != rounds+2 {
		t.Fatalf("%d tool runs, %d model calls", len(res.Uses), len(m.requests))
	}
	// The denial reached the model before it answered, and the answer ends on the model's own.
	if got := join(m.messages(t, rounds+1)); !strings.Contains(got, lookedUpEnough) {
		t.Errorf("the denial didn't reach the model: %s", got)
	}
	var final struct{ Role, Content string }
	_ = json.Unmarshal(res.Messages[len(res.Messages)-1], &final)
	if res.Finish != "stop" || final.Role != "assistant" || !strings.Contains(final.Content, "Read internals/file.go") {
		t.Errorf("the answer ends on the model's partial one: finish %s, %+v", res.Finish, final)
	}
	if strings.Contains(join(s.log), "stopped looking things up") {
		t.Errorf("the engine closed the answer instead of the model: %s", join(s.log))
	}
}

// What the model refuses is the call's result, with nothing else said.
func TestTheModelRefuses(t *testing.T) {
	m := &scripted{answers: []string{`400 refuses: {"error":{"message":"too long"}}`}}
	res, s := run(t, m, request(`[{"role":"user","content":"Hi."}]`))
	if res.Status != 400 || !strings.Contains(string(res.Error), "too long") || len(s.log) != 0 {
		t.Errorf("status %d, error %s, saw %v", res.Status, res.Error, s.log)
	}
}

// Servers differ in how they stream a call: its name after the first piece of its arguments, no
// index, no id, thinking under either name.
func TestOddStreams(t *testing.T) {
	late := map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "function": map[string]any{"arguments": `{"path"`}}}}
	name := map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"name": "view", "arguments": `:"a"}`}}}}
	whole := func(id, n, args string) map[string]any {
		return map[string]any{"tool_calls": []any{map[string]any{"id": id, "function": map[string]any{"name": n, "arguments": args}}}}
	}
	m := &scripted{answers: []string{
		sse("tool_calls", map[string]any{"reasoning": "Hm. "}, map[string]any{"reasoning_content": "Right."}, late, name),
		sse("tool_calls", whole("a", "view", `{"path":"b"}`), whole("b", "zunft_echo", `{"word":"w"}`), whole("", "view", "")),
	}}
	_, s := run(t, m, request(`[{"role":"user","content":"Go."}]`, "view"))
	if got, want := join(s.log), `think:Hm.  | think:Right. | call 0 c1 view {"path":"a"}`; got != want {
		t.Errorf("a late name:\n %s\nwant\n %s", got, want)
	}
	res, s := run(t, m, request(`[{"role":"user","content":"Go."}]`, "view"))
	if len(s.log) != 4 || !strings.HasPrefix(s.log[0], `call 0 a view {"path":"b"}`) || !strings.HasPrefix(s.log[1], "call 1 call_") {
		t.Errorf("calls without an index: %s", join(s.log))
	}
	var msg struct {
		ToolCalls []struct {
			ID       string
			Function struct{ Name, Arguments string }
		} `json:"tool_calls"`
	}
	_ = json.Unmarshal(res.Messages[0], &msg)
	if len(msg.ToolCalls) != 3 || msg.ToolCalls[2].ID == "" || msg.ToolCalls[2].Function.Arguments != "{}" {
		t.Errorf("the answer kept: %+v", msg.ToolCalls)
	}
}

func TestMarker(t *testing.T) {
	ref := NewRef()
	uses := []*ToolUse{
		{Did: "searched the team's memory for “retry”"},
		{Doing: "reading billing-api: nope.go", Did: "read billing-api: nope.go", Failed: true},
		{Did: "suggested the case “Retry with backoff”", Case: &SuggestedCase{URL: "https://zunft.example.com/work?suggestion=1"}},
	}
	line := Marker(uses, ref)
	want := "> Zunft searched the team's memory for “retry”; tried reading billing-api: nope.go; suggested the case “Retry with backoff” (open it: https://zunft.example.com/work?suggestion=1). (ref " + ref + ")\n\n"
	if line != want {
		t.Errorf("marker:\n%s\nwant\n%s", line, want)
	}
	// The line is found in an answer, as a string or in parts, and taken out of it.
	for _, content := range []string{
		`"Let me look.\n\n` + strings.ReplaceAll(strings.TrimSpace(line), `"`, `\"`) + `\n\nIt retries three times."`,
		`[{"type":"text","text":"Let me look.\n\n` + strings.TrimSpace(line) + `  \n\nIt retries three times."}]`,
	} {
		if got := markerRef(json.RawMessage(content)); got != ref {
			t.Errorf("ref in %s = %q", content, got)
		}
		clean := string(withoutMarker(json.RawMessage(`{"role":"assistant","content":` + content + `}`)))
		if strings.Contains(clean, "Zunft") || !strings.Contains(clean, `Let me look.\n\n\nIt retries three times.`) && !strings.Contains(clean, `Let me look.\n\nIt retries three times.`) {
			t.Errorf("without the line: %s", clean)
		}
	}
	if got := markerRef(json.RawMessage(`"> Zunft is great. (ref nothing)"`)); got != "" {
		t.Errorf("found a reference where there's none: %q", got)
	}
}

// What an answer names is looked for in what the model was shown.
func TestUnchecked(t *testing.T) {
	shown := []string{
		"How does retry work in billing-api?",
		"billing-api at 0a1b2c3d4e, internal/retry/retry.go, lines 1 to 20 of 20:\n1\tpackage retry\n",
		"cmd/api/main.go:12: retry.Payment(charge)\n",
		"- PAY-123 (Bug, Done): Payments retried without waiting\n",
	}
	answer := "See `internal/retry/retry.go:5`, billing-api/internal/retry/retry.go and ./cmd/api/main.go, wired in internal/app/wire.go and other/retry.go (PAY-123, PAY-999, UTF-8). " +
		"The docs at https://example.com/docs/retry.md say more, and README.md too; config/retry.yaml sets the wait."
	got := unchecked(answer, shown, []string{"PAY"})
	if want := "internal/app/wire.go other/retry.go config/retry.yaml PAY-999"; strings.Join(got, " ") != want {
		t.Errorf("unchecked = %v, want %s", got, want)
	}
	if got := unchecked("Nothing named here.", shown, nil); len(got) != 0 {
		t.Errorf("unchecked = %v", got)
	}
}

// A conversation that outgrows half the model's context loses its oldest turns from the model's
// view, never the question.
func TestConversationFits(t *testing.T) {
	th := &Threads{ContextWindow: 8000} // 16,000 characters
	long := strings.Repeat("x", 6000)
	answer := func(s string) []byte {
		b, _ := json.Marshal([]map[string]string{{"role": "assistant", "content": s}})
		return b
	}
	turns := []dbq.ChatTurn{
		{Question: "one", Status: "done", Messages: answer(long)},
		{Question: "two", Status: "done", Messages: answer(long)},
		{Question: "unanswered", Status: "failed"},
		{Question: "three", Status: "done", Messages: answer(long)},
	}
	msgs, forgotten := th.conversation(core.User{DisplayName: "Lena"}, "", turns, "four")
	var roles []string
	for _, m := range msgs {
		var v struct{ Role, Content string }
		_ = json.Unmarshal(m, &v)
		roles = append(roles, v.Role+":"+v.Content[:min(len(v.Content), 5)])
	}
	if got, want := strings.Join(roles, " "), "system:You a user:two assistant:xxxxx user:three assistant:xxxxx user:four"; got != want || forgotten != 1 {
		t.Errorf("the model reads %s (forgot %d), want %s", got, forgotten, want)
	}
}

func TestNamesRepo(t *testing.T) {
	names := []string{"example-org/billing-api", "ui"}
	for answer, want := range map[string]bool{
		"We have billing-api and more.":      true,
		"See **example-org/billing-api**.":   true,
		"It is billing-api.":                 true,
		"Read billing-api.go first.":         false,
		"billing-api-v2 is something else.":  false,
		"The billing api is gone.":           false,
		"A ui is too short a name to count.": false,
		"":                                   false,
	} {
		if got := namesRepo(answer, names); got != want {
			t.Errorf("%q: %v, want %v", answer, got, want)
		}
	}
}

// A call of a tool there isn't is answered by Zunft with the name the model likely meant, and
// never reaches the caller; the model then goes on.
func TestAMisspelledToolIsAnswered(t *testing.T) {
	m := &scripted{answers: []string{
		sse("tool_calls", call(0, "c1", "zuft_echo", `{"word":"x"}`), call(1, "c2", "veiw", `{}`), call(2, "c3", "nothing_like_it", `{}`)),
		sse("stop", text("Done.")),
	}}
	res, s := run(t, m, request(`[{"role":"user","content":"Go."}]`, "view"))
	if got := join(s.log); got != "text:Done." {
		t.Errorf("the caller saw %s", got)
	}
	got := m.messages(t, 1)
	want := []string{
		"tool There is no tool named zuft_echo. Did you mean zunft_echo? Call it by that name.",
		"tool There is no tool named veiw. Did you mean view? Call it by that name.",
		"tool There is no tool named nothing_like_it. The tools are: view, zunft_echo. Use one of them, by its name exactly as written, or answer without one.",
	}
	if len(got) != 6 || strings.Join(got[3:], " | ") != strings.Join(want, " | ") {
		t.Errorf("the model read %s", join(got))
	}
	if res.Finish != "stop" || len(res.Uses) != 0 {
		t.Errorf("finish %s, uses %d", res.Finish, len(res.Uses))
	}
}

// The model gets its thinking back with the calls it made in Zunft's rounds, under the name its
// server sent it by (D118); renaming what a harness sends back is the model proxy's.
func TestTheThinkingGoesBackWithTheCalls(t *testing.T) {
	m := &scripted{answers: []string{
		sse("tool_calls", map[string]any{"reasoning": "Look it up."}, call(0, "c1", "zunft_echo", `{"word":"x"}`)),
		sse("stop", text("Done.")),
	}}
	res, _ := run(t, m, request(`[{"role":"user","content":"Go."}]`, "view"))
	var msgs []map[string]any
	if err := json.Unmarshal(m.requests[1]["messages"], &msgs); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%v/%v", msgs[2]["reasoning_content"], msgs[2]["reasoning"]); got != "<nil>/Look it up." {
		t.Errorf("Zunft's round went back as %s", got)
	}
	if !strings.Contains(string(res.Messages[0]), `"reasoning":"Look it up."`) {
		t.Errorf("the round kept %s", res.Messages[0])
	}
}

func TestWithoutThinking(t *testing.T) {
	msgs := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"Go."}`),
		json.RawMessage(`{"role":"assistant","content":"Done.","reasoning":"Hm.","reasoning_content":"Hm."}`),
	}
	got := withoutThinking(msgs)
	if string(got[0]) != string(msgs[0]) || string(got[1]) != `{"content":"Done.","role":"assistant"}` {
		t.Errorf("got %s", got)
	}
}

// A harness with many tools gets the first of them listed, and how many more there are.
func TestAWrongNameListsAtMostSoManyTools(t *testing.T) {
	var names []string
	for i := range maxNamed + 5 {
		names = append(names, fmt.Sprintf("tool%03d", i))
	}
	got := unknownTool("opencode-config", names)
	if !strings.Contains(got, "tool079 and 5 more.") || strings.Contains(got, "tool080") {
		t.Errorf("got %s", got)
	}
}

// A reply with nothing in it is asked for once more; the word that asks isn't kept.
func TestAnEmptyReplyIsAskedForAgain(t *testing.T) {
	m := &scripted{answers: []string{
		sse("stop", map[string]any{"reasoning_content": "Hmm."}),
		sse("stop", text("Here it is.")),
	}}
	res, s := run(t, m, request(`[{"role":"user","content":"Go."}]`))
	if got := join(s.log); got != "think:Hmm. | text:Here it is." {
		t.Errorf("the caller saw %s", got)
	}
	var msgs []struct{ Role, Content string }
	_ = json.Unmarshal(m.requests[1]["messages"], &msgs)
	if last := msgs[len(msgs)-1]; last.Role != "user" || !strings.Contains(last.Content, "your last reply was empty") {
		t.Errorf("the second call ends with %+v", last)
	}
	if len(res.Messages) != 1 {
		t.Errorf("kept %d messages", len(res.Messages))
	}
	// Twice empty: it ends there, with the empty reply.
	m = &scripted{answers: []string{sse("stop"), sse("stop")}}
	if res, _ = run(t, m, request(`[{"role":"user","content":"Go."}]`)); len(m.requests) != 2 || len(res.Messages) != 1 {
		t.Errorf("twice empty: %d calls, %d messages", len(m.requests), len(res.Messages))
	}
}

func TestDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		d    int
	}{{"zuft_read_file", "zunft_read_file", 1}, {"veiw", "view", 2}, {"", "abc", 3}, {"same", "same", 0}} {
		if got := distance(c.a, c.b); got != c.d {
			t.Errorf("distance(%q, %q) = %d, want %d", c.a, c.b, got, c.d)
		}
	}
}
