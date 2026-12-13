package llm

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Fake is the scripted fake model: an OpenAI-compatible endpoint inside Zunft, for UI work
// and tests without any model (ZUNFT_LLM_URL=fake). It answers chat calls from a script,
// stores Mem0's extraction input as one fact, and computes embeddings from the words of a
// text, so texts that share words are similar.
type Fake struct {
	script FakeScript
	sleep  func(context.Context, time.Duration)
}

// FakeScript configures the fake model. Every field is optional.
//
//	{
//	  "ttftMs": 200, "tokensPerSecond": 40, "embeddingDims": 1024,
//	  "rules": [{"match": "(?i)deploy", "reply": "Deploys happen on weekdays."}]
//	}
type FakeScript struct {
	TTFTMs          int        `json:"ttftMs"`
	TokensPerSecond float64    `json:"tokensPerSecond"`
	EmbeddingDims   int        `json:"embeddingDims"`
	Rules           []FakeRule `json:"rules"`
}

// FakeRule answers with Reply when Match (a regular expression) matches the last user message.
// With Calls, it first calls those tools, one per answer and in order, each once the result of
// the one before is in the conversation, and answers with Reply after the last: enough to walk
// a tool loop without a model. A call of a tool the request doesn't offer ends the walk.
type FakeRule struct {
	Match string     `json:"match"`
	Reply string     `json:"reply"`
	Calls []FakeCall `json:"calls"`
	re    *regexp.Regexp
}

// FakeCall is a tool call the fake model makes.
type FakeCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

const fakeDefaultReply = "Scripted reply from Zunft's fake model."

// NewFake loads the script from path; an empty path uses the defaults.
func NewFake(path string) (*Fake, error) {
	var s FakeScript
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("fake model script %s: %w", path, err)
		}
	}
	for i := range s.Rules {
		re, err := regexp.Compile(s.Rules[i].Match)
		if err != nil {
			return nil, fmt.Errorf("fake model script: rule %d: %w", i+1, err)
		}
		s.Rules[i].re = re
	}
	if s.TTFTMs <= 0 {
		s.TTFTMs = 200
	}
	if s.TokensPerSecond <= 0 {
		s.TokensPerSecond = 40
	}
	if s.EmbeddingDims <= 0 {
		s.EmbeddingDims = 1024
	}
	return &Fake{script: s, sleep: sleepCtx}, nil
}

// sleepCtx waits for d, or until the caller hangs up.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat/completions"):
		f.chat(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/embeddings"):
		f.embeddings(w, r)
	default:
		http.NotFound(w, r)
	}
}

type fakeTool struct {
	Function struct {
		Name string `json:"name"`
	} `json:"function"`
}

type fakeMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// text returns a message's content, whether it's a string or a list of parts.
func (m fakeMessage) text() string {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(m.Content, &parts)
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func (f *Fake) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Messages       []fakeMessage `json:"messages"`
		Stream         bool          `json:"stream"`
		Tools          []fakeTool    `json:"tools"`
		ResponseFormat *struct {
			Type string `json:"type"`
		} `json:"response_format"`
		StreamOptions *struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":{"message":"invalid JSON"}}`, http.StatusBadRequest)
		return
	}
	var system, lastUser strings.Builder
	prompt := 0
	results := 0 // tools' results since the last user message
	for _, m := range req.Messages {
		t := m.text()
		prompt += len(t)
		switch m.Role {
		case "system":
			system.WriteString(t)
		case "user":
			lastUser.Reset()
			lastUser.WriteString(t)
			results = 0
		case "tool":
			results++
		}
	}
	jsonOut := req.ResponseFormat != nil && req.ResponseFormat.Type == "json_object"
	reply := f.reply(system.String(), lastUser.String(), jsonOut)
	var call *FakeCall
	for _, r := range f.script.Rules {
		if len(r.Calls) == 0 || !r.re.MatchString(lastUser.String()) {
			continue
		}
		if results < len(r.Calls) && slices.ContainsFunc(req.Tools, func(t fakeTool) bool { return t.Function.Name == r.Calls[results].Name }) {
			call, reply = &r.Calls[results], ""
		}
		break
	}
	usage := map[string]int{"prompt_tokens": tokens(prompt), "completion_tokens": tokens(len(reply))}
	usage["total_tokens"] = usage["prompt_tokens"] + usage["completion_tokens"]
	id := fmt.Sprintf("chatcmpl-fake-%d", time.Now().UnixNano())
	ttft := time.Duration(f.script.TTFTMs) * time.Millisecond
	perToken := time.Duration(float64(time.Second) / f.script.TokensPerSecond)

	// The tool call, as the answer carries it: whole in an answer, in one piece of a stream.
	var toolCalls []any
	finish := "stop"
	if call != nil {
		args := string(call.Arguments)
		if args == "" {
			args = "{}"
		}
		toolCalls = []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_fake_%d", time.Now().UnixNano()), "type": "function",
			"function": map[string]any{"name": call.Name, "arguments": args},
		}}
		finish = "tool_calls"
	}
	if !req.Stream {
		f.sleep(r.Context(), ttft+time.Duration(usage["completion_tokens"])*perToken)
		msg := map[string]any{"role": "assistant", "content": reply}
		if toolCalls != nil {
			msg["tool_calls"] = toolCalls
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "object": "chat.completion", "model": "fake",
			"choices": []any{map[string]any{"index": 0, "finish_reason": finish, "message": msg}},
			"usage":   usage,
		})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{
			"id": id, "object": "chat.completion.chunk", "model": "fake",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		}
	}
	f.sleep(r.Context(), ttft)
	if toolCalls != nil {
		send(chunk(map[string]any{"role": "assistant", "tool_calls": toolCalls}, nil))
	} else {
		for i, piece := range pieces(reply) {
			if r.Context().Err() != nil {
				return
			}
			if i > 0 {
				f.sleep(r.Context(), time.Duration(max(1, tokens(len(piece))))*perToken)
			}
			delta := map[string]any{"content": piece}
			if i == 0 {
				delta["role"] = "assistant"
			}
			send(chunk(delta, nil))
		}
	}
	send(chunk(map[string]any{}, finish))
	if req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
		send(map[string]any{"id": id, "object": "chat.completion.chunk", "model": "fake", "choices": []any{}, "usage": usage})
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// reply picks the answer: a scripted rule, Mem0's extraction, or the default.
func (f *Fake) reply(system, lastUser string, jsonOut bool) string {
	for _, r := range f.script.Rules {
		if r.re.MatchString(lastUser) {
			return r.Reply
		}
	}
	if jsonOut && strings.Contains(system, "Memory Extractor") {
		// Mem0's extraction: keep the new messages as one fact.
		var facts []map[string]string
		if text := mem0NewMessages(lastUser); text != "" {
			facts = append(facts, map[string]string{"id": "0", "text": text})
		}
		b, _ := json.Marshal(map[string]any{"memory": facts})
		return string(b)
	}
	if jsonOut {
		return "{}"
	}
	return fakeDefaultReply
}

// mem0NewMessages returns the text of the "## New Messages" section of Mem0's extraction
// prompt, without the "user: " prefixes.
func mem0NewMessages(prompt string) string {
	_, rest, ok := strings.Cut(prompt, "## New Messages\n")
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "\n## ")
	var lines []string
	for l := range strings.SplitSeq(rest, "\n") {
		l = strings.TrimSpace(l)
		for _, p := range []string{"user: ", "assistant: "} {
			l = strings.TrimPrefix(l, p)
		}
		if l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, " ")
}

func (f *Fake) embeddings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input      json.RawMessage `json:"input"`
		Dimensions int             `json:"dimensions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":{"message":"invalid JSON"}}`, http.StatusBadRequest)
		return
	}
	var inputs []string
	var one string
	if json.Unmarshal(req.Input, &one) == nil {
		inputs = []string{one}
	} else if err := json.Unmarshal(req.Input, &inputs); err != nil {
		http.Error(w, `{"error":{"message":"input must be a string or a list of strings"}}`, http.StatusBadRequest)
		return
	}
	dims := cmp.Or(req.Dimensions, f.script.EmbeddingDims)
	data := make([]any, len(inputs))
	total := 0
	for i, in := range inputs {
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": wordVector(in, dims)}
		total += tokens(len(in))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list", "model": "fake", "data": data,
		"usage": map[string]int{"prompt_tokens": total, "total_tokens": total},
	})
}

// wordVector hashes each word of the text into one of dims buckets (with a sign), then
// normalises: texts that share words get similar vectors.
func wordVector(text string, dims int) []float64 {
	v := make([]float64, dims)
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, word := range words {
		h := sha256.Sum256([]byte(word))
		i := binary.BigEndian.Uint32(h[:4]) % uint32(dims)
		if h[4]&1 == 0 {
			v[i]++
		} else {
			v[i]--
		}
	}
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	if norm == 0 {
		v[0], norm = 1, 1
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	return v
}

// tokens estimates tokens from characters, like most tokenizers on English: four per token.
func tokens(chars int) int { return max(1, (chars+3)/4) }

// pieces splits a reply into streamed chunks of a few words.
func pieces(s string) []string {
	words := strings.SplitAfter(s, " ")
	var out []string
	for i := 0; i < len(words); i += 3 {
		out = append(out, strings.Join(words[i:min(i+3, len(words))], ""))
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}
