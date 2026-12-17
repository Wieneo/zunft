// Package chat answers a person's chat calls with what Zunft knows in reach (D116). The model
// gets Zunft's tools next to the caller's own. When it calls one of Zunft's, Zunft runs it, hands
// the model the result and lets it go on; a call of one of the caller's tools goes back to the
// caller, as it would from the model itself. So a harness that points its model address at Zunft
// has the team's memory, repositories, services and Jira without setting anything up, and the
// chat in the UI is the same loop with no tools but Zunft's.
//
// The tools only read, except for a note into the person's memory, and they are Go functions
// with fixed arguments: no shell, so no sandbox.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"zunft/internal/core"
	"zunft/internal/llm"
)

// defaultLookupRounds is how many times in one answer the model may look things up before it has
// to answer, when the engine's LookupRounds is 0. Past the last round it is told to answer with
// what it found and to ask the one question that would let it finish; a model that still asks
// after an explicit instruction to answer has its answer closed for it. (D116)
const defaultLookupRounds = 25

// lookedUpEnough is the result of a call of Zunft's tool past the answer's last lookup round:
// the model must answer then, with what it found and what it could not check, so the answer ends
// on its own partial one and the question that would finish it, not on the engine's close.
const lookedUpEnough = "You have looked up enough for this answer. Answer now with what you have: the best answer you can from what you found, what you could not check, and the one question whose answer would let you finish the rest. What you found is kept: a new question starts with a fresh set of lookups."

const (
	toolTimeout    = 45 * time.Second
	maxResultChars = 48000
)

// Model is the internal model: the model proxy, which records the calls.
type Model interface {
	// Serve makes a chat call and writes the model's answer to w as it comes.
	Serve(ctx context.Context, caller llm.Caller, request []byte, w http.ResponseWriter) error
}

// Sink receives a call's answer while it's made.
type Sink interface {
	// Reasoning and Text are the model's thinking and its answer, piece by piece.
	Reasoning(text string)
	Text(text string)
	// CallDelta is a piece of a call of one of the caller's own tools. Its id and name come with
	// the first piece; index counts the caller's calls in this answer from 0.
	CallDelta(index int, id, name, args string)
	// ToolStart and ToolEnd frame one of Zunft's tools at work.
	ToolStart(use *ToolUse)
	ToolEnd(use *ToolUse)
}

// ToolUse is one call of one of Zunft's tools.
type ToolUse struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	// Doing says what it does, for the person waiting ("searching the team's memory for …"), and
	// Did the same once it's done ("searched the team's memory for …").
	Doing string `json:"doing"`
	Did   string `json:"did"`
	// Result is what the model got.
	Result string `json:"result"`
	// Failed: the tool refused the call or broke; Result says why, for the model.
	Failed  bool         `json:"failed,omitempty"`
	Sources []ChatSource `json:"sources,omitempty"`
	// Case is the case it suggested, for the person to open.
	Case *SuggestedCase `json:"case,omitempty"`
	// ThoughtAt is how much of the model's thinking came before it, in bytes: where it goes in
	// the log of what was thought and looked up.
	ThoughtAt int `json:"thoughtAt,omitempty"`
}

// ChatSource is something an answer can rest on: what a tool found, for people to look up.
type ChatSource struct {
	Kind  string `json:"kind" enum:"memory,repo,file,issue,service,briefing"`
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
}

// Request is one chat call to answer.
type Request struct {
	User core.User
	// Caller is how the model calls are recorded.
	Caller llm.Caller
	// Body is the call as an OpenAI chat request: its messages, its own tools if it has any, and
	// whatever else it sets, which reaches the model unchanged.
	Body map[string]json.RawMessage
	// Tools are Zunft's tools on offer. One that shares its name with a tool of the caller's is
	// left out: the caller's wins.
	Tools []Tool
	// Instructions tell the model what Zunft's tools are for. They go at the end of the system
	// prompt, so everything before them stays as the caller wrote it.
	Instructions string
}

// Result is what a call added to the conversation.
type Result struct {
	// Status is 200, or the model's status when it refused a call; Error is its answer then.
	Status int
	Error  []byte
	// Messages: the model's answers and the results of Zunft's tools, in order. The last is the
	// answer the caller gets: text, or calls of the caller's tools.
	Messages []json.RawMessage
	// Uses are Zunft's tools as they ran.
	Uses   []*ToolUse
	Finish string
	// Usage: the last model call's prompt, which is the conversation's size now, and the output
	// of all of them.
	Usage Usage
}

type Engine struct {
	Model Model
	Log   *slog.Logger
	// LookupRounds is how many times in one answer the model may call Zunft's tools before it has
	// to answer; 0: defaultLookupRounds. Past the last round it is told to answer with what it
	// found (lookedUpEnough), and one that still asks has its answer closed for it.
	LookupRounds int
}

// lookups is how many lookup rounds one answer gets.
func (e *Engine) lookups() int {
	if e.LookupRounds > 0 {
		return e.LookupRounds
	}
	return defaultLookupRounds
}

// Run answers a call. An error means it broke off (the caller hung up, the model was
// unreachable); what the model refused is in the result.
func (e *Engine) Run(ctx context.Context, req Request, sink Sink) (Result, error) {
	res := Result{Status: http.StatusOK}
	var messages, callerTools []json.RawMessage
	if err := json.Unmarshal(req.Body["messages"], &messages); err != nil {
		return res, core.Invalid("The request has no list of messages.")
	}
	if raw := req.Body["tools"]; len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &callerTools); err != nil {
			return res, core.Invalid("The request's tools aren't a list.")
		}
	}
	taken := map[string]bool{}
	// names are the tools on offer as the model reads them: the caller's, then Zunft's.
	var names []string
	for _, t := range callerTools {
		var d struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}
		if json.Unmarshal(t, &d) == nil && !taken[d.Function.Name] {
			taken[d.Function.Name] = true
			names = append(names, d.Function.Name)
		}
	}
	own := map[string]*Tool{}
	var ownDefs []json.RawMessage
	for i := range req.Tools {
		t := &req.Tools[i]
		if taken[t.Name] {
			continue
		}
		own[t.Name] = t
		ownDefs = append(ownDefs, t.definition())
		names = append(names, t.Name)
	}
	messages = withInstructions(messages, req.Instructions)

	body := maps.Clone(req.Body)
	body["stream"] = json.RawMessage("true")
	// A reply with nothing in it (small models sometimes end on their thinking) is asked for
	// once more, with a word that it was empty. The word isn't kept in the conversation.
	nudged := false
	// A call past the last lookup round is denied (lookedUpEnough), and the round after that gets
	// an explicit instruction to answer (enoughNudge); a call past that ends the answer, so a
	// model that never stops can't hold the call.
	refusals := 0
	for round := 0; ; round++ {
		// Past the last round Zunft's tools are no longer on offer.
		tools := callerTools
		if round < e.lookups() {
			tools = append(append([]json.RawMessage{}, callerTools...), ownDefs...)
		}
		if len(tools) > 0 {
			body["tools"], _ = json.Marshal(tools)
		} else {
			delete(body, "tools")
			delete(body, "tool_choice")
		}
		conversation := append(append([]json.RawMessage{}, messages...), res.Messages...)
		if nudged {
			conversation = append(conversation, emptyNudge)
		} else if refusals > 0 {
			conversation = append(conversation, enoughNudge)
		}
		body["messages"], _ = json.Marshal(conversation)
		raw, err := json.Marshal(body)
		if err != nil {
			return res, err
		}
		// Only the caller's own tools go back to it. A call of anything else is Zunft's to answer:
		// its own tools, and a name the model got wrong.
		reader := &answerReader{sink: sink, own: func(name string) bool { return !taken[name] }}
		if err := e.Model.Serve(ctx, req.Caller, raw, reader); err != nil {
			return res, err
		}
		ans := reader.done()
		if ans.status != http.StatusOK {
			res.Status, res.Error = ans.status, ans.errBody
			return res, nil
		}
		if ans.usage != nil {
			res.Usage.PromptTokens = ans.usage.PromptTokens
			res.Usage.CompletionTokens += ans.usage.CompletionTokens
			res.Usage.TotalTokens = res.Usage.PromptTokens + res.Usage.CompletionTokens
		}
		if strings.TrimSpace(ans.content) == "" && len(ans.calls) == 0 && !nudged {
			nudged = true
			continue
		}
		nudged = false
		res.Messages = append(res.Messages, ans.message())
		res.Finish = ans.finish
		var mine []ToolCall
		theirs := 0
		for _, c := range ans.calls {
			if taken[c.Name] {
				theirs++
			} else {
				mine = append(mine, c)
			}
		}
		if len(mine) == 0 {
			return res, nil
		}
		refused := false // a call was denied past the last lookup round, this round
		for _, c := range mine {
			use := &ToolUse{ID: c.ID, Name: c.Name, Args: json.RawMessage(c.Args)}
			if !json.Valid(use.Args) {
				use.Args, _ = json.Marshal(c.Args)
			}
			switch {
			case own[c.Name] == nil:
				// Not a tool there is: the model is told so, with the name it likely meant or
				// the names there are. The log keeps what models get wrong.
				use.Failed, use.Result = true, unknownTool(c.Name, names)
				e.Log.Info("chat: the model called a tool there isn't", "name", clip(c.Name, 80), "caller", req.Caller.Kind+"/"+req.Caller.Name)
				// Past the last round this is a refusal too: a model that guesses names instead
				// of answering must be closed for it like one that calls what exists.
				refused = refused || round >= e.lookups()
			case round < e.lookups():
				e.use(ctx, req.User, own[c.Name], c, use, sink)
				res.Uses = append(res.Uses, use)
			default:
				// Past the last lookup round: the denial tells the model to answer with what it
				// found, so the answer ends on its own partial one, not on the engine's close.
				use.Failed, use.Result = true, lookedUpEnough
				refused = true
			}
			msg, _ := json.Marshal(map[string]any{"role": "tool", "tool_call_id": c.ID, "content": use.Result})
			res.Messages = append(res.Messages, msg)
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if theirs > 0 {
			// The caller runs its tools before the model goes on.
			res.Finish = "tool_calls"
			return res, nil
		}
		if refused {
			refusals++
		}
		if refused && refusals > 1 {
			// It asked again although the denial and then an explicit instruction to answer were
			// already in the conversation, and the tools are gone: close the answer for it, so
			// the conversation ends on an answer and not on a question to a tool.
			note := "I stopped looking things up here: this took more steps than one answer gets. What I found is kept; ask again, more narrowly, and I'll go on from it."
			sink.Text(note)
			msg, _ := json.Marshal(map[string]any{"role": "assistant", "content": note})
			res.Messages = append(res.Messages, msg)
			res.Finish = "stop"
			return res, nil
		}
	}
}

// use runs one of Zunft's tools for the model. Whatever goes wrong becomes the tool's result:
// the model can act on a refusal, and a tool that breaks mustn't end the person's call.
func (e *Engine) use(ctx context.Context, u core.User, t *Tool, c ToolCall, use *ToolUse, sink Sink) {
	use.Doing, use.Did = t.phrase(use.Args)
	sink.ToolStart(use)
	defer sink.ToolEnd(use)
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	found, err := func() (found Found, err error) {
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("panic: %v", v)
			}
		}()
		return t.Run(ctx, u, use.Args)
	}()
	switch {
	case err == nil:
		if len(found.Text) > maxResultChars {
			found.Text = found.Text[:maxResultChars] + "\n… (cut here: ask for less at a time)"
		}
		use.Result, use.Sources, use.Case = found.Text, found.Sources, found.Case
	case isRefusal(err):
		use.Failed, use.Result = true, err.Error()
	default:
		e.Log.Warn("chat: tool failed", "tool", c.Name, "err", err)
		use.Failed, use.Result = true, "This lookup failed on Zunft's side. Go on without it, and say that you couldn't look it up."
	}
}

// isRefusal: an error written for whoever asked, which the model may read.
func isRefusal(err error) bool {
	if _, ok := errors.AsType[*core.ValidationError](err); ok {
		return true
	}
	_, ok := errors.AsType[*core.ForbiddenError](err)
	return ok
}

// emptyNudge follows a reply that had nothing in it.
var emptyNudge, _ = json.Marshal(map[string]string{
	"role":    "user",
	"content": "(Zunft: your last reply was empty. Answer now, in text, with what you found so far.)",
})

// enoughNudge follows a call of a denied tool: the model must answer with what it has, even
// when the answer is partial, and ask the one question that would let it finish.
var enoughNudge, _ = json.Marshal(map[string]string{
	"role":    "user",
	"content": "(Zunft: the lookups for this answer are used up. Answer now, in text, with the best answer you can, what you could not check, and the one question whose answer would let you finish the rest. What you found is kept: a new question starts with a fresh set of lookups.)",
})

// maxNamed is how many tools the answer to a wrong name lists at most.
const maxNamed = 80

// unknownTool is the result of a call of a tool there isn't. It names the tool the model likely
// meant, one of those on offer at most two letters away; with none that close, it lists the tools
// there are, in the order the model was given them, so the model can find the right one (a
// harness's skill, say, is loaded with its tool for reading files, not called by its name).
func unknownTool(name string, names []string) string {
	best, dist := "", 3
	for _, n := range names {
		if d := distance(name, n); d < dist {
			best, dist = n, d
		}
	}
	msg := "There is no tool named " + clip(name, 80) + "."
	switch {
	case best != "":
		msg += " Did you mean " + best + "? Call it by that name."
	case len(names) > 0:
		listed := names[:min(len(names), maxNamed)]
		msg += " The tools are: " + strings.Join(listed, ", ")
		if more := len(names) - len(listed); more > 0 {
			msg += fmt.Sprintf(" and %d more", more)
		}
		msg += ". Use one of them, by its name exactly as written, or answer without one."
	}
	return msg
}

// clip shortens a name the model made up to at most n bytes.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// distance is the edit distance between two names.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// withoutThinking leaves the model's thinking out of a conversation's answers, for answers that
// are done: a model reads the thinking only of the answer it's working on. (The model proxy puts
// the thinking that stays under the name the model's server reads it by, D118.)
func withoutThinking(messages []json.RawMessage) []json.RawMessage {
	out := slices.Clone(messages)
	for i, m := range out {
		var msg map[string]json.RawMessage
		if json.Unmarshal(m, &msg) != nil {
			continue
		}
		n := len(msg)
		for _, f := range []string{"reasoning_content", "reasoning"} {
			delete(msg, f)
		}
		if len(msg) < n {
			out[i], _ = json.Marshal(msg)
		}
	}
	return out
}

// withInstructions puts Zunft's instructions at the end of the system prompt, or in one of their
// own where the caller sent none.
func withInstructions(messages []json.RawMessage, instructions string) []json.RawMessage {
	if strings.TrimSpace(instructions) == "" {
		return messages
	}
	out := append([]json.RawMessage{}, messages...)
	for i, m := range out {
		var msg map[string]json.RawMessage
		if json.Unmarshal(m, &msg) != nil {
			continue
		}
		var role string
		_ = json.Unmarshal(msg["role"], &role)
		if role != "system" && role != "developer" {
			continue
		}
		var text string
		var parts []json.RawMessage
		switch {
		case json.Unmarshal(msg["content"], &text) == nil:
			msg["content"], _ = json.Marshal(strings.TrimRight(text, "\n") + "\n\n" + instructions)
		case json.Unmarshal(msg["content"], &parts) == nil:
			part, _ := json.Marshal(map[string]string{"type": "text", "text": instructions})
			msg["content"], _ = json.Marshal(append(parts, part))
		default:
			continue
		}
		out[i], _ = json.Marshal(msg)
		return out
	}
	sys, _ := json.Marshal(map[string]string{"role": "system", "content": instructions})
	return append([]json.RawMessage{sys}, out...)
}
