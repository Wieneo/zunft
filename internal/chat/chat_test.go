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
	"zunft/internal/llm"
)

// scripted is a model that answers each call with the next answer of a script, and keeps what it
// was asked.
type scripted struct {
	answers  []string
	requests []map[string]json.RawMessage
	callers  []llm.Caller
}

func (m *scripted) Serve(_ context.Context, caller llm.Caller, request []byte, w http.ResponseWriter) error {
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
			return Found{Text: in.Word + " for " + u.DisplayName, Sources: []Source{{Kind: "memory", Label: in.Word}}}, nil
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
	e := &Engine{Model: m, Log: slog.New(slog.DiscardHandler)}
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

// A model that never stops asking gets the tools taken away, is told to answer, and has its
// answer closed for it when it asks again.
func TestTheRoundsEnd(t *testing.T) {
	m := &scripted{}
	for range MaxRounds + 1 {
		m.answers = append(m.answers, sse("tool_calls", call(0, "c", "zunft_echo", `{"word":"again"}`)))
	}
	res, s := run(t, m, request(`[{"role":"user","content":"Loop."}]`))
	if len(m.requests) != MaxRounds+1 || len(res.Uses) != MaxRounds {
		t.Fatalf("%d model calls, %d tool runs", len(m.requests), len(res.Uses))
	}
	if m.tools(t, MaxRounds-1) != "zunft_echo" || m.tools(t, MaxRounds) != "" {
		t.Errorf("tools in the last rounds: %q, %q", m.tools(t, MaxRounds-1), m.tools(t, MaxRounds))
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
		{Did: "read billing-api: nope.go", Failed: true},
		{Did: "suggested the case “Retry with backoff”", Case: &SuggestedCase{URL: "https://zunft.example.com/work?suggestion=1"}},
	}
	line := Marker(uses, ref)
	want := "> Zunft searched the team's memory for “retry”; tried: read billing-api: nope.go; suggested the case “Retry with backoff” (open it: https://zunft.example.com/work?suggestion=1). (ref " + ref + ")\n\n"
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
