package chat

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
)

func newCallID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "call_" + hex.EncodeToString(b)
}

// ToolCall is a tool call of the model, whole.
type ToolCall struct {
	ID   string
	Name string
	Args string // the arguments as the model wrote them: JSON, if it got it right
}

// Usage is what one model call used.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// answer is one model call's answer, put together from its stream.
type answer struct {
	status    int    // the model's HTTP status
	errBody   []byte // its body when the status isn't 200
	content   string
	reasoning string
	// thinkingField is the name the server gave the thinking, "" when there was none.
	thinkingField string
	calls         []ToolCall
	finish        string
	usage         *Usage
}

// message is the answer as the assistant message that goes back into the conversation, with the
// model's thinking under the name its server sent it by, which is the name it reads it by. A
// model working through tool calls needs the thinking that led to them: gpt-oss without it
// writes calls as text and gets tool names wrong. Chat templates drop the thinking of answers
// before the last question, so it costs nothing once the answer is done.
func (a *answer) message() json.RawMessage {
	msg := map[string]any{"role": "assistant", "content": a.content}
	if a.reasoning != "" {
		msg[cmp.Or(a.thinkingField, "reasoning_content")] = a.reasoning
	}
	if len(a.calls) > 0 {
		calls := make([]map[string]any, len(a.calls))
		for i, c := range a.calls {
			calls[i] = map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args}}
		}
		msg["tool_calls"] = calls
	}
	b, _ := json.Marshal(msg)
	return b
}

// answerReader takes the model's streamed answer as the proxy writes it (it is the call's
// response writer) and passes it on while it comes: text and thinking as they are, and the tool
// calls that aren't Zunft's piece by piece, so a harness sees its own calls build up as it would
// without Zunft in between. Zunft's calls are held back; they're run when the answer is complete.
type answerReader struct {
	header http.Header
	ans    answer
	sink   Sink
	// own reports whether a tool is one of Zunft's.
	own func(name string) bool

	line  []byte
	calls []*streamCall // by the model's index
	next  int           // the next index for a call passed on
	// reasoningField is the name the model's server gives its thinking, for Zunft's own lines.
	reasoningField string
}

type streamCall struct {
	id, name string
	args     strings.Builder
	routed   bool // whose it is is known, which takes its name
	own      bool
	index    int // its index among the calls passed on
	held     string
}

func (r *answerReader) Header() http.Header {
	if r.header == nil {
		r.header = http.Header{}
	}
	return r.header
}

func (r *answerReader) WriteHeader(status int) {
	if r.ans.status == 0 {
		r.ans.status = status
	}
}

func (r *answerReader) Flush() {}

const maxErrBody = 64 << 10

func (r *answerReader) Write(b []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	if r.ans.status != http.StatusOK {
		if len(r.ans.errBody)+len(b) <= maxErrBody {
			r.ans.errBody = append(r.ans.errBody, b...)
		}
		return len(b), nil
	}
	r.line = append(r.line, b...)
	for {
		i := bytes.IndexByte(r.line, '\n')
		if i < 0 {
			break
		}
		r.event(r.line[:i])
		r.line = r.line[i+1:]
	}
	return len(b), nil
}

// chunk is one piece of a streamed answer, as OpenAI-compatible servers send it.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
}

func (r *answerReader) event(line []byte) {
	payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
	payload = bytes.TrimSpace(payload)
	if !ok || len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	var c chunk
	if json.Unmarshal(payload, &c) != nil {
		return
	}
	if c.Usage != nil {
		r.ans.usage = c.Usage
	}
	if len(c.Choices) == 0 {
		return
	}
	ch := c.Choices[0]
	d := ch.Delta
	if think := d.ReasoningContent + d.Reasoning; think != "" {
		if r.reasoningField == "" {
			r.reasoningField = "reasoning_content"
			if d.ReasoningContent == "" {
				r.reasoningField = "reasoning"
			}
		}
		r.ans.reasoning += think
		r.sink.Reasoning(think)
	}
	if d.Content != "" {
		r.ans.content += d.Content
		r.sink.Text(d.Content)
	}
	for _, tc := range d.ToolCalls {
		// Servers number the calls of one answer. One that doesn't sends each call whole: a new
		// id or another name starts the next call.
		i := len(r.calls) - 1
		if tc.Index != nil {
			i = *tc.Index
		} else if i < 0 || (tc.ID != "" && r.calls[i].id != "" && tc.ID != r.calls[i].id) ||
			(tc.Function.Name != "" && r.calls[i].name != "") {
			i = len(r.calls)
		}
		if i < 0 || i > len(r.calls)+16 {
			continue
		}
		for len(r.calls) <= i {
			r.calls = append(r.calls, &streamCall{})
		}
		r.piece(r.calls[i], tc.ID, tc.Function.Name, tc.Function.Arguments)
	}
	if ch.FinishReason != "" {
		r.ans.finish = ch.FinishReason
	}
}

// piece adds a piece of a tool call. Whose the call is shows with its name, which comes first on
// every server known; pieces before it are held until then.
func (r *answerReader) piece(c *streamCall, id, name, args string) {
	if id != "" {
		c.id = id
	}
	c.name += name
	c.args.WriteString(args)
	if !c.routed {
		if c.name == "" {
			c.held += args
			return
		}
		c.routed, c.own = true, r.own(c.name)
		if c.id == "" {
			c.id = newCallID() // a server that gives none: the results need one to name
		}
		if c.own {
			return
		}
		c.index = r.next
		r.next++
		r.sink.CallDelta(c.index, c.id, c.name, c.held+args)
		return
	}
	if !c.own && args != "" {
		r.sink.CallDelta(c.index, "", "", args)
	}
}

// done closes the answer: the calls in the model's order, each with an id.
func (r *answerReader) done() *answer {
	if len(r.line) > 0 {
		r.event(r.line)
		r.line = nil
	}
	for _, c := range r.calls {
		if c.name == "" {
			continue
		}
		args := c.args.String()
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		r.ans.calls = append(r.ans.calls, ToolCall{ID: c.id, Name: c.name, Args: args})
	}
	r.ans.thinkingField = r.reasoningField
	return &r.ans
}
