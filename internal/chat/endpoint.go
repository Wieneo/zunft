package chat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"zunft/internal/core"
	"zunft/internal/llm"
)

// ModelName is the model a harness asks for to have Zunft's tools with it. The internal model
// under its own name is the same model without them.
const ModelName = "zunft"

// HarnessInstructions tell the model in a harness what Zunft's tools are for. They come last in
// the system prompt, after everything the harness says, so they start with what a small model
// would otherwise lose there: the harness's own tools still do the work.
const HarnessInstructions = `# Zunft

You work inside the person's coding tool, as its instructions above describe. Its own tools do the work on this machine: reading and changing files, running commands, loading its skills. Use them as those instructions say.

The tools whose names start with ` + Prefix + ` come from Zunft, the company's AI hub, and only read what the company knows: the team's memory, every repository of the company with its summary and its code, its services and, where connected, Jira.
- Before a task in one of the company's repositories, call ` + Prefix + `get_briefing with its name.
- Look the company's own code, services, conventions and earlier decisions up before you answer. What the ` + Prefix + ` tools return counts for more than what you remember.
- A repository of the company that isn't your working directory is not on this machine: read it with ` + Prefix + `list_files, ` + Prefix + `read_file and ` + Prefix + `search_code. ` + Prefix + `search_code without a repository searches all of them, limited to files by name if you like (go.mod, *.proto).
- When a lookup finds nothing, try other words, the list of repositories or a summary before you give up.
- When you learn something worth keeping, call ` + Prefix + `propose_memory with one short fact. Never secrets, credentials or personal data.
- When the person wants Zunft's agents to build or change something in one of the company's repositories, call ` + Prefix + `suggest_case and give them the link. They open the case themselves.
- Say what an answer rests on: the file and its lines, the issue's key, or the team's memory.
- Call a tool only by a name on offer, exactly as it is written.`

const maxBody = 16 << 20

// Proxy is the model proxy as the endpoint uses it.
type Proxy interface {
	Model
	// Chat answers a call as it is, without Zunft's tools.
	Chat(w http.ResponseWriter, r *http.Request, caller llm.Caller)
	// ChatModel is the internal model's name.
	ChatModel() string
}

// Endpoint is Zunft's model endpoint for people's harnesses (D116): OpenAI-compatible, behind
// the ingress, with a personal token as the API key. A harness that asks for the model "zunft"
// gets the internal model with Zunft's tools in reach: Zunft runs them and the harness never
// sees them. Any other model name is the internal model as it is.
//
// The calls take no slot at the model gate: the gate is Zunft's own share of the model, and
// people come before it. They are recorded like every call, without their content.
type Endpoint struct {
	Core      *core.Core
	Proxy     Proxy
	Engine    *Engine
	Knowledge *Knowledge
	Store     *Store
	Log       *slog.Logger
}

// Handler serves /v1/models and /v1/chat/completions.
func (e *Endpoint) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := e.user(w, r); !ok {
			return
		}
		data := []any{map[string]any{"id": ModelName, "object": "model", "owned_by": "zunft"}}
		if m := e.Proxy.ChatModel(); m != "" && m != ModelName {
			data = append(data, map[string]any{"id": m, "object": "model", "owned_by": "zunft"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	})
	mux.HandleFunc("POST /v1/chat/completions", e.chat)
	return mux
}

// instructions are what the model in a harness is told about Zunft, with the list of
// repositories, so that it knows their names without looking.
func (e *Endpoint) instructions(ctx context.Context) string {
	if list := e.Knowledge.RepoList(ctx); list != "" {
		return HarnessInstructions + "\n\n" + list
	}
	return HarnessInstructions
}

func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "zunft_error"}})
}

// user is the person whose token the request carries.
func (e *Endpoint) user(w http.ResponseWriter, r *http.Request) (core.User, bool) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	u, _, err := e.Core.UserForToken(r.Context(), strings.TrimSpace(token))
	if errors.Is(err, core.ErrNotFound) {
		apiError(w, http.StatusUnauthorized, "Invalid or missing token: use a personal token from Zunft (Your tokens) as the API key.")
		return core.User{}, false
	}
	if err != nil {
		e.Log.Error("model endpoint: check token", "err", err)
		apiError(w, http.StatusInternalServerError, "Couldn't check the token.")
		return core.User{}, false
	}
	return u, true
}

// withTools reports whether a call gets Zunft's tools: it asks for the model "zunft", and it
// brings tools of its own that the model may call. A harness's side calls (a title for the
// session, a summary of it) bring none and pass through as they are; with tools in reach, a
// model would start looking things up for a title.
func withTools(body map[string]json.RawMessage) bool {
	var model, choice string
	_ = json.Unmarshal(body["model"], &model)
	if model != ModelName {
		return false
	}
	var tools []json.RawMessage
	if json.Unmarshal(body["tools"], &tools) != nil || len(tools) == 0 {
		return false
	}
	_ = json.Unmarshal(body["tool_choice"], &choice)
	return choice != "none"
}

func (e *Endpoint) chat(w http.ResponseWriter, r *http.Request) {
	u, ok := e.user(w, r)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		apiError(w, http.StatusRequestEntityTooLarge, "The request is too large.")
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		apiError(w, http.StatusBadRequest, "The request is not a JSON object.")
		return
	}
	caller := llm.Caller{Kind: "person", Name: "harness", Ungated: true}
	var messages []json.RawMessage
	if err := json.Unmarshal(body["messages"], &messages); err != nil {
		apiError(w, http.StatusBadRequest, "The request has no list of messages.")
		return
	}
	// Whatever the call is, the model reads the conversation with the rounds Zunft ran in it:
	// a summary of the session should know what was looked up, too.
	expanded, err := e.Store.Expand(r.Context(), u.ID, messages)
	if err != nil {
		e.Log.Warn("model endpoint: expand rounds", "err", err)
		expanded = messages
	}
	body["messages"], _ = json.Marshal(expanded)
	e.Log.Debug("model endpoint: call", "user", u.ID, "messages", len(messages), "put back", len(expanded)-len(messages), "tools", withTools(body))
	if !withTools(body) {
		plain, _ := json.Marshal(body)
		r.Body = io.NopCloser(bytes.NewReader(plain))
		r.ContentLength = int64(len(plain))
		e.Proxy.Chat(w, r, caller)
		return
	}

	var stream bool
	_ = json.Unmarshal(body["stream"], &stream)
	var opts struct {
		IncludeUsage bool `json:"include_usage"`
	}
	_ = json.Unmarshal(body["stream_options"], &opts)
	sink := &harnessSink{w: w, stream: stream, usage: opts.IncludeUsage, ref: NewRef(), id: "chatcmpl-" + NewRef(), created: time.Now().Unix()}
	res, err := e.Engine.Run(r.Context(), Request{
		User: u, Caller: caller, Body: body, Tools: e.Knowledge.Tools(r.Context(), true), Instructions: e.instructions(r.Context()),
	}, sink)
	if len(res.Uses) > 0 {
		// Kept even when the harness hung up meanwhile: what was looked up is still true when it
		// asks again.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
		if serr := e.Store.SaveRounds(ctx, u.ID, sink.ref, res.Messages); serr != nil {
			e.Log.Warn("model endpoint: keep rounds", "err", serr)
		}
		cancel()
	}
	if err != nil && r.Context().Err() == nil {
		e.Log.Warn("model endpoint: call broke off", "err", err)
	}
	sink.finish(res, err)
}

// harnessSink writes an answer to a harness as an OpenAI chat completion, streamed or whole. The
// harness sees one answer of the model: its text of every round, the calls of its own tools,
// and for what Zunft did in between, a line in the model's thinking while a tool runs and one
// line in the text afterwards (Marker).
type harnessSink struct {
	w       http.ResponseWriter
	stream  bool
	usage   bool // the harness asked for the usage in the stream
	ref     string
	id      string
	created int64

	started bool
	wrote   bool       // text went out
	pending []*ToolUse // Zunft's tools that ran and aren't named in the text yet

	// The answer as it builds up, when it isn't streamed.
	content, thinking strings.Builder
	calls             []*ToolCall
}

func (s *harnessSink) chunk(delta map[string]any, finish any) {
	if !s.started {
		s.started = true
		h := s.w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no") // a proxy in front must not hold the stream back
		s.w.WriteHeader(http.StatusOK)
		delta["role"] = "assistant"
	}
	s.send(map[string]any{
		"id": s.id, "object": "chat.completion.chunk", "created": s.created, "model": ModelName,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
}

func (s *harnessSink) send(v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(s.w, "data: %s\n\n", b)
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *harnessSink) Reasoning(text string) {
	if !s.stream {
		s.thinking.WriteString(text)
		return
	}
	s.chunk(map[string]any{"reasoning_content": text}, nil)
}

func (s *harnessSink) text(text string) {
	s.wrote = true
	if !s.stream {
		s.content.WriteString(text)
		return
	}
	s.chunk(map[string]any{"content": text}, nil)
}

// named writes the line for Zunft's tools that ran since the last text, before whatever comes
// next: the model's text, a call of the harness's tools, or the end.
func (s *harnessSink) named() {
	if len(s.pending) == 0 {
		return
	}
	line := Marker(s.pending, s.ref)
	if s.wrote {
		line = "\n\n" + line
	}
	s.pending = nil
	s.text(line)
}

func (s *harnessSink) Text(text string) {
	s.named()
	s.text(text)
}

func (s *harnessSink) CallDelta(index int, id, name, args string) {
	s.named()
	if !s.stream {
		for len(s.calls) <= index {
			s.calls = append(s.calls, &ToolCall{})
		}
		c := s.calls[index]
		if id != "" {
			c.ID = id
		}
		c.Name += name
		c.Args += args
		return
	}
	call := map[string]any{"index": index, "function": map[string]any{"arguments": args}}
	if name != "" {
		call["id"], call["type"] = id, "function"
		call["function"] = map[string]any{"name": name, "arguments": args}
	}
	s.chunk(map[string]any{"tool_calls": []any{call}}, nil)
}

func (s *harnessSink) ToolStart(use *ToolUse) {
	if s.stream {
		s.chunk(map[string]any{"reasoning_content": "Zunft is " + use.Doing + "…\n"}, nil)
	}
}

func (s *harnessSink) ToolEnd(use *ToolUse) { s.pending = append(s.pending, use) }

// finish ends the answer: with the model's last word, or with what went wrong.
func (s *harnessSink) finish(res Result, err error) {
	failed := ""
	switch {
	case err != nil:
		failed = "The model is unreachable."
		if ve, ok := errors.AsType[*core.ValidationError](err); ok {
			failed = ve.Msg
		}
	case res.Status != http.StatusOK:
		if !s.started {
			// The model refused the call before anything went out: its answer, as it is.
			s.w.Header().Set("Content-Type", "application/json")
			s.w.WriteHeader(res.Status)
			_, _ = s.w.Write(res.Error)
			return
		}
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(res.Error, &e)
		failed = cmp.Or(e.Error.Message, fmt.Sprintf("The model answered with status %d.", res.Status))
	}
	if failed != "" {
		if !s.started {
			status := http.StatusBadGateway
			if _, ok := errors.AsType[*core.ValidationError](err); ok {
				status = http.StatusBadRequest
			}
			apiError(s.w, status, failed)
			return
		}
		s.send(map[string]any{"error": map[string]any{"message": failed, "type": "zunft_error"}})
		fmt.Fprint(s.w, "data: [DONE]\n\n")
		return
	}
	s.named()
	finish := cmp.Or(res.Finish, "stop")
	if !s.stream {
		msg := map[string]any{"role": "assistant", "content": s.content.String()}
		if s.thinking.Len() > 0 {
			msg["reasoning_content"] = s.thinking.String()
		}
		if len(s.calls) > 0 {
			calls := make([]any, len(s.calls))
			for i, c := range s.calls {
				calls[i] = map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args}}
			}
			msg["tool_calls"] = calls
		}
		s.w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(s.w).Encode(map[string]any{
			"id": s.id, "object": "chat.completion", "created": s.created, "model": ModelName,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
			"usage":   res.Usage,
		})
		return
	}
	s.chunk(map[string]any{}, finish)
	if s.usage {
		s.send(map[string]any{
			"id": s.id, "object": "chat.completion.chunk", "created": s.created, "model": ModelName,
			"choices": []any{}, "usage": res.Usage,
		})
	}
	fmt.Fprint(s.w, "data: [DONE]\n\n")
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}
