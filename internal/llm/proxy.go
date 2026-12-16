package llm

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// Caller is who makes a model call: one of Zunft's services (Mem0), an agent run, or a person
// (the chat, or their harness through Zunft's model endpoint, D116).
type Caller struct {
	Kind     string    // "service", "run" or "person"
	Name     string    // the service, e.g. "mem0"; the run's role, e.g. "qa"; for a person "chat" or "harness"
	RunID    uuid.UUID // for runs
	Priority Priority
	// Ungated: the call takes no slot at the gate and doesn't move the limit. A person's calls
	// (D116): the limit is Zunft's own share of the model, and people come before it.
	Ungated bool
}

// PriorityLabel is the caller's priority as the call records name it: "none" for a call that
// doesn't wait at the gate.
func (c Caller) PriorityLabel() string {
	if c.Ungated {
		return "none"
	}
	return c.Priority.String()
}

// RunHooks connect the proxy to agent runs: their token budget and their transcript.
type RunHooks interface {
	// BudgetLeft reports whether the run is active and has tokens left.
	BudgetLeft(ctx context.Context, runID uuid.UUID) (bool, error)
	Charge(ctx context.Context, runID uuid.UUID, tokens int) error
	// ExtendDeadline moves the run's deadline by the time a call waited for a slot.
	ExtendDeadline(ctx context.Context, runID uuid.UUID, waited time.Duration) error
	// Transcript records the messages new to a call, and the model's answer.
	Transcript(ctx context.Context, runID uuid.UUID, input []json.RawMessage, output json.RawMessage) error
}

// Label names the caller in metrics and on the capacity page (never a run's ID: one series
// per role, not per run).
func (c Caller) Label() string { return c.Kind + "/" + c.Name }

// Authenticate maps a bearer token to a caller.
type Authenticate func(ctx context.Context, token string) (Caller, bool)

// ServiceTokens authenticates Zunft's own services by their tokens: Mem0's, configured, and the
// worker's (WorkerToken), for its own calls such as reading Jira issues.
func ServiceTokens(mem0Token, workerToken string) Authenticate {
	return func(_ context.Context, token string) (Caller, bool) {
		if mem0Token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(mem0Token)) == 1 {
			return Caller{Kind: "service", Name: "mem0", Priority: PriorityMemory}, true
		}
		if workerToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(workerToken)) == 1 {
			return Caller{Kind: "service", Name: "indexer", Priority: PrioritySweep}, true
		}
		return Caller{}, false
	}
}

// WorkerToken is the worker's token for the model proxy, derived from ZUNFT_SECRET_KEY, which
// server and worker share: no secret more to configure. Empty without a key.
func WorkerToken(secretKey string) string {
	if secretKey == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(secretKey))
	m.Write([]byte("zunft worker model calls"))
	return hex.EncodeToString(m.Sum(nil))
}

// HTTPComplete makes chat calls through the model proxy over HTTP, for processes without one:
// the worker. base is the server's internal address.
func HTTPComplete(base, token string) func(ctx context.Context, request []byte) ([]byte, error) {
	client := &http.Client{} // the caller's context bounds it: a call may wait at the gate
	endpoint := strings.TrimRight(base, "/") + "/llm/v1/chat/completions"
	return func(ctx context.Context, request []byte) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(request))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("model call: %w", err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("model call: %d: %s", res.StatusCode, strings.TrimSpace(upstreamMessage(body)))
		}
		return body, nil
	}
}

type ProxyConfig struct {
	// OpenAI-compatible base URL ending in /v1, "fake", or empty (no model).
	Upstream       string
	APIKey         string
	Model          string
	EmbeddingModel string
	// EmbeddingUpstream sends embedding calls to a second endpoint, e.g. a provider that
	// serves an embedding model but no chat model. Empty: embeddings go to Upstream too,
	// with APIKey.
	EmbeddingUpstream string
	EmbeddingAPIKey   string
	FakeScript        string
	// A chat call is slow when its first token takes longer than TargetTTFT, or it takes
	// longer than TargetTTFT plus its output at TargetRate tokens per second.
	TargetTTFT time.Duration
	TargetRate float64
}

// Call is one finished model call.
type Call struct {
	Started      time.Time
	Caller       Caller
	Endpoint     string // "chat" or "embeddings"
	Stream       bool
	Status       int // 0 when the model didn't answer
	Error        string
	QueueWait    time.Duration
	TTFT         *time.Duration // streamed answers only
	Duration     time.Duration
	PromptTokens *int
	OutputTokens *int
	Slow         bool
	LimitAtStart int
	RunID        *uuid.UUID
}

// Recorder stores and counts finished calls. It must not block.
type Recorder interface{ Record(Call) }

// Proxy is the OpenAI-compatible endpoint for runs and Mem0, mounted at /llm. It sets the
// model, waits for a slot at the gate, forwards to the upstream with Zunft's key, streams
// the answer back and measures it. Callers never see the upstream key.
type Proxy struct {
	cfg  ProxyConfig
	gate Limiter
	auth Authenticate
	rec  Recorder
	runs RunHooks // nil: no runs
	log  *slog.Logger

	// rp forwards to Upstream; embRP to EmbeddingUpstream when it differs, and is nil then
	// forwarding falls back to rp. Nil rp: no model.
	rp    *httputil.ReverseProxy
	embRP *httputil.ReverseProxy

	// thinkingField is the name the model's server gives the model's thinking, once an answer has
	// carried some: the name the thinking in a conversation goes back under (D118).
	thinkingField atomic.Pointer[string]
}

// WithRuns lets the proxy serve agent runs.
func (p *Proxy) WithRuns(h RunHooks) *Proxy {
	p.runs = h
	return p
}

const maxRequestBody = 16 << 20

func NewProxy(cfg ProxyConfig, gate Limiter, auth Authenticate, rec Recorder, log *slog.Logger) (*Proxy, error) {
	p := &Proxy{cfg: cfg, gate: gate, auth: auth, rec: rec, log: log}
	if cfg.Upstream == "" && cfg.EmbeddingUpstream == "" {
		return p, nil
	}
	if cfg.Upstream != "" {
		target, transport := (*url.URL)(nil), http.RoundTripper(http.DefaultTransport)
		if cfg.Upstream == "fake" {
			fake, err := NewFake(cfg.FakeScript)
			if err != nil {
				return nil, err
			}
			target, transport = &url.URL{Scheme: "http", Host: "fake-model", Path: "/v1"}, handlerTransport{fake}
		} else {
			u, err := url.Parse(cfg.Upstream)
			if err != nil {
				return nil, err
			}
			target = u
		}
		p.rp = newReverseProxy(target, transport, cfg.APIKey, p)
	}
	if cfg.EmbeddingUpstream != "" && cfg.EmbeddingUpstream != cfg.Upstream {
		eu, err := url.Parse(cfg.EmbeddingUpstream)
		if err != nil {
			return nil, err
		}
		key := cfg.EmbeddingAPIKey
		if key == "" {
			key = cfg.APIKey
		}
		p.embRP = newReverseProxy(eu, nil, key, p)
	}
	return p, nil
}

// newReverseProxy builds the forwarding half of the proxy: it rewrites the request onto
// target, sends Zunft's key, and observes the answer for the call's measurements and
// record. proxy only carries the log and the thinking field.
func newReverseProxy(target *url.URL, transport http.RoundTripper, apiKey string, p *Proxy) *httputil.ReverseProxy {
	t := http.RoundTripper(http.DefaultTransport)
	if transport != nil {
		t = transport
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Header = http.Header{"Content-Type": {"application/json"}}
			if pr.In.Header.Get("Accept") != "" {
				pr.Out.Header.Set("Accept", pr.In.Header.Get("Accept"))
			}
			if apiKey != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+apiKey)
			}
		},
		Transport:     t,
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			c := callFrom(res.Request.Context())
			c.Status = res.StatusCode
			stream := strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream")
			res.Body = &observer{rc: res.Body, c: c, stream: stream}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			c := callFrom(r.Context())
			c.Error, c.failed = err.Error(), true
			if r.Context().Err() == nil {
				p.log.Warn("model call failed", "caller", c.Caller.Label(), "err", err)
				apiError(w, http.StatusBadGateway, "The model is unreachable.")
			}
		},
	}
	return rp
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	caller, ok := p.auth(r.Context(), token)
	if !ok || token == "" {
		apiError(w, http.StatusUnauthorized, "Invalid or missing token.")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		p.models(w)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		p.forward(w, r, caller, "chat")
	case r.Method == http.MethodPost && r.URL.Path == "/v1/embeddings":
		p.forward(w, r, caller, "embeddings")
	default:
		apiError(w, http.StatusNotFound, "Unknown endpoint.")
	}
}

func (p *Proxy) models(w http.ResponseWriter) {
	data := []any{}
	for _, m := range []string{p.cfg.Model, p.cfg.EmbeddingModel} {
		if m != "" {
			data = append(data, map[string]any{"id": m, "object": "model", "owned_by": "zunft"})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, caller Caller, endpoint string) {
	rp := p.rp
	if endpoint == "embeddings" && p.embRP != nil {
		rp = p.embRP
	}
	if rp == nil {
		apiError(w, http.StatusServiceUnavailable, "No model is configured (ZUNFT_LLM_URL).")
		return
	}
	body, err := p.normalise(w, r, endpoint)
	if err != nil {
		return
	}
	run := caller.RunID != uuid.Nil
	if run {
		if p.runs == nil {
			apiError(w, http.StatusServiceUnavailable, "This Zunft doesn't serve runs.")
			return
		}
		ok, err := p.runs.BudgetLeft(r.Context(), caller.RunID)
		if err != nil {
			p.log.Error("model proxy: run budget", "run", caller.RunID, "err", err)
			apiError(w, http.StatusInternalServerError, "Couldn't check the run's budget.")
			return
		}
		if !ok {
			apiError(w, http.StatusTooManyRequests, "This run has ended or used up its token budget.")
			return
		}
	}
	c := &callState{Call: Call{Caller: caller, Endpoint: endpoint, Stream: body.stream}, transcript: run}
	if run {
		id := caller.RunID
		c.RunID = &id
	}
	queued := time.Now()
	release := func(Sample) {}
	if endpoint == "chat" && !caller.Ungated {
		// Embeddings are short and run on their own model; only chat calls take a slot, and a
		// person's don't either (D116).
		rel, err := p.gate.Acquire(r.Context(), caller.Priority)
		if err != nil && r.Context().Err() == nil {
			p.log.Error("model proxy: gate", "err", err)
			apiError(w, http.StatusServiceUnavailable, "Couldn't get a slot at the model gate.")
			return
		}
		if err != nil {
			// The caller gave up while waiting. Recorded, so a queue too long for the
			// harnesses shows on the Capacity page and in the run.
			c.Started, c.QueueWait, c.LimitAtStart = queued, time.Since(queued), p.gate.Limit()
			c.Error = fmt.Sprintf("The caller gave up after %s waiting for a slot.", c.QueueWait.Round(time.Second))
			p.rec.Record(c.Call)
			return
		}
		release = rel
	}
	c.LimitAtStart = p.gate.Limit()
	c.Started = time.Now()
	c.QueueWait = c.Started.Sub(queued)

	out := r.Clone(context.WithValue(r.Context(), callKey{}, c))
	out.URL.Path = strings.TrimPrefix(r.URL.Path, "/v1")
	out.URL.RawPath = ""
	out.Body = io.NopCloser(bytes.NewReader(body.json))
	out.ContentLength = int64(len(body.json))
	// The endpoint's own proxy: embeddings may go to a second upstream (EmbeddingUpstream),
	// and its Key/ModifyResponse only observe, so the selection is safe in the defer below.
	serve := rp
	// Deferred: when the client hangs up mid-stream, ReverseProxy aborts with a panic
	// (http.ErrAbortHandler) that the server recovers. The slot must be released and the call
	// recorded all the same, or the leaked slot blocks every later call.
	defer func() {
		aborted := recover()
		if f := c.thinkName; f != "" {
			p.thinkingField.Store(&f)
		}
		c.finish(r.Context().Err() != nil || aborted != nil)
		release(p.judge(c))
		p.rec.Record(c.Call)
		if run {
			p.afterRunCall(c, body.json)
		}
		if aborted != nil {
			panic(aborted)
		}
	}()
	serve.ServeHTTP(w, out)
}

// afterRunCall charges the call's tokens to the run and adds it to the run's transcript.
func (p *Proxy) afterRunCall(c *callState, request []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tokens := 0
	if c.PromptTokens != nil {
		tokens += newPromptTokens(request, *c.PromptTokens, c.Endpoint == "chat")
	}
	if c.OutputTokens != nil {
		tokens += *c.OutputTokens
	}
	if err := p.runs.Charge(ctx, c.Caller.RunID, tokens); err != nil {
		p.log.Warn("model proxy: charge run", "run", c.Caller.RunID, "err", err)
	}
	if err := p.runs.ExtendDeadline(ctx, c.Caller.RunID, c.QueueWait); err != nil {
		p.log.Warn("model proxy: extend run deadline", "run", c.Caller.RunID, "err", err)
	}
	if c.Endpoint != "chat" {
		return
	}
	if err := p.runs.Transcript(ctx, c.Caller.RunID, newMessages(request), c.answer()); err != nil {
		p.log.Warn("model proxy: run transcript", "run", c.Caller.RunID, "err", err)
	}
}

// newMessages returns the messages a call adds to the conversation: everything after the
// last answer of the model, or all of them on the first call. Harnesses resend the whole
// conversation each time, so this reconstructs the transcript without keeping state.
// newPromptTokens is the part of a chat call's prompt the run hasn't sent before: an agent sends
// its whole conversation with every call, so charging the full prompt each time counts the same
// history again and again, and a run of a few dozen calls used up its budget while the model read
// little that was new. The share is the new messages' share of all messages, by size; a call
// without an earlier answer in it (the first, or one after the harness summarised the
// conversation) is new in full, as is anything that isn't a chat call.
func newPromptTokens(request []byte, prompt int, chat bool) int {
	if !chat || prompt <= 0 {
		return prompt
	}
	var req struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(request, &req) != nil {
		return prompt
	}
	total := 0
	for _, m := range req.Messages {
		total += len(m)
	}
	fresh := 0
	for _, m := range newMessages(request) {
		fresh += len(m)
	}
	if total == 0 || fresh >= total {
		return prompt
	}
	return (prompt*fresh + total - 1) / total
}

func newMessages(request []byte) []json.RawMessage {
	var req struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(request, &req) != nil {
		return nil
	}
	start := 0
	for i, m := range req.Messages {
		var role struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(m, &role) == nil && role.Role == "assistant" {
			start = i + 1
		}
	}
	return req.Messages[start:]
}

type normalised struct {
	json   []byte
	stream bool
}

// normalise sets the configured model, asks for token usage in streamed answers, and puts the
// thinking in the conversation under the name the model's server reads it by. All other fields
// pass through unchanged.
func (p *Proxy) normalise(w http.ResponseWriter, r *http.Request, endpoint string) (normalised, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		apiError(w, http.StatusRequestEntityTooLarge, "The request is too large.")
		return normalised{}, err
	}
	var req map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil || req == nil {
		apiError(w, http.StatusBadRequest, "The request is not a JSON object.")
		return normalised{}, errors.New("invalid JSON")
	}
	var n normalised
	if endpoint == "chat" {
		req["model"] = p.cfg.Model
		n.stream, _ = req["stream"].(bool)
		if n.stream {
			opts, _ := req["stream_options"].(map[string]any)
			if opts == nil {
				opts = map[string]any{}
			}
			opts["include_usage"] = true
			req["stream_options"] = opts
		}
		if field := p.thinkingField.Load(); field != nil {
			thinkingAs(req, *field)
		}
	} else {
		req["model"] = cmp.Or(p.cfg.EmbeddingModel, p.cfg.Model)
	}
	n.json, err = json.Marshal(req)
	return n, err
}

// thinkingFields are the names model servers give the model's thinking: vLLM, LiteLLM and
// harnesses use the first, Ollama the second.
var thinkingFields = [2]string{"reasoning_content", "reasoning"}

// thinkingAs puts the thinking of the answers in a chat request under field, the name the
// model's server reads it by (D118). Harnesses send the thinking back under the name they know:
// OpenCode as reasoning_content, which Ollama doesn't read. A model working through tool calls
// without the thinking that led to them writes calls as text and gets tool names wrong.
func thinkingAs(req map[string]any, field string) {
	other := thinkingFields[0]
	switch field {
	case thinkingFields[0]:
		other = thinkingFields[1]
	case thinkingFields[1]:
	default:
		return
	}
	msgs, _ := req["messages"].([]any)
	for _, m := range msgs {
		msg, ok := m.(map[string]any)
		if !ok || msg["role"] != "assistant" {
			continue
		}
		think, ok := msg[other]
		if !ok {
			continue
		}
		delete(msg, other)
		if _, has := msg[field]; !has {
			msg[field] = think
		}
	}
}

// judge decides how the call counts for the adaptive limit.
func (p *Proxy) judge(c *callState) Sample {
	s := Sample{Start: c.Started}
	switch {
	case c.callerGone:
		s.Ignore = true
	case c.failed, c.Status == http.StatusTooManyRequests, c.Status >= 500:
		s.Slow = true
	case c.Status != http.StatusOK:
		s.Ignore = true // a bad request says nothing about capacity
	default:
		if c.TTFT != nil && *c.TTFT > p.cfg.TargetTTFT {
			s.Slow = true
		}
		if c.OutputTokens != nil && *c.OutputTokens > 0 && p.cfg.TargetRate > 0 {
			budget := p.cfg.TargetTTFT + time.Duration(float64(*c.OutputTokens)/p.cfg.TargetRate*float64(time.Second))
			if c.Duration > budget {
				s.Slow = true
			}
		}
	}
	c.Slow = s.Slow
	return s
}

func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "zunft_proxy_error"}})
}

type callKey struct{}

func callFrom(ctx context.Context) *callState { return ctx.Value(callKey{}).(*callState) }

// callState collects what the proxy sees of one call while it streams.
type callState struct {
	Call
	transcript bool // keep the answer, for a run's transcript
	content    strings.Builder
	reasoning  strings.Builder
	thinkName  string // the name the server gave the model's thinking, "" while none came
	toolCalls  []*toolCall
	failed     bool // no answer from the model
	complete   bool // the whole answer went through
	callerGone bool
	firstToken time.Time
	line       []byte       // unfinished line of a streamed answer
	body       bytes.Buffer // an answer that isn't streamed, up to maxObservedBody
	prompt     *int
	output     *int
}

const (
	maxObservedBody = 4 << 20
	maxLine         = 1 << 20
)

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type toolCall struct {
	ID   string
	Name string
	Args strings.Builder
}

type streamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// collect adds a streamed delta to the answer kept for the transcript.
func (c *callState) collect(content, reasoning string, calls []streamToolCall) {
	c.content.WriteString(content)
	c.reasoning.WriteString(reasoning)
	for _, tc := range calls {
		for len(c.toolCalls) <= tc.Index {
			c.toolCalls = append(c.toolCalls, &toolCall{})
		}
		t := c.toolCalls[tc.Index]
		if tc.ID != "" {
			t.ID = tc.ID
		}
		if tc.Function.Name != "" {
			t.Name = tc.Function.Name
		}
		t.Args.WriteString(tc.Function.Arguments)
	}
}

// answer is the model's answer as one assistant message, for the transcript.
func (c *callState) answer() json.RawMessage {
	if !c.Stream {
		var res struct {
			Choices []struct {
				Message json.RawMessage `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(c.body.Bytes(), &res) == nil && len(res.Choices) > 0 {
			return res.Choices[0].Message
		}
		return nil
	}
	msg := map[string]any{"role": "assistant", "content": c.content.String()}
	if c.reasoning.Len() > 0 {
		msg["reasoning"] = c.reasoning.String()
	}
	if len(c.toolCalls) > 0 {
		calls := make([]map[string]any, len(c.toolCalls))
		for i, t := range c.toolCalls {
			calls[i] = map[string]any{"id": t.ID, "type": "function", "function": map[string]any{"name": t.Name, "arguments": t.Args.String()}}
		}
		msg["tool_calls"] = calls
	}
	b, _ := json.Marshal(msg)
	return b
}

func (c *callState) observe(b []byte, stream bool) {
	if !stream {
		if c.body.Len()+len(b) <= maxObservedBody {
			c.body.Write(b)
		}
		return
	}
	c.line = append(c.line, b...)
	for {
		i := bytes.IndexByte(c.line, '\n')
		if i < 0 {
			break
		}
		c.event(c.line[:i])
		c.line = c.line[i+1:]
	}
	if len(c.line) > maxLine {
		c.line = nil
	}
}

// event reads one line of a streamed answer: the first token, and the usage at the end.
func (c *callState) event(line []byte) {
	payload, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
	payload = bytes.TrimSpace(payload)
	if !ok || len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content          string           `json:"content"`
				Reasoning        string           `json:"reasoning"`
				ReasoningContent string           `json:"reasoning_content"`
				ToolCalls        []streamToolCall `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
		Usage *usage `json:"usage"`
	}
	if json.Unmarshal(payload, &chunk) != nil {
		return
	}
	if c.transcript && len(chunk.Choices) > 0 {
		d := chunk.Choices[0].Delta
		c.collect(d.Content, d.Reasoning+d.ReasoningContent, d.ToolCalls)
	}
	for _, ch := range chunk.Choices {
		d := ch.Delta
		if c.thinkName == "" {
			switch {
			case d.ReasoningContent != "":
				c.thinkName = thinkingFields[0]
			case d.Reasoning != "":
				c.thinkName = thinkingFields[1]
			}
		}
		if c.firstToken.IsZero() && (d.Content != "" || d.Reasoning != "" || d.ReasoningContent != "" || len(d.ToolCalls) > 0) {
			c.firstToken = time.Now()
		}
	}
	if chunk.Usage != nil {
		c.prompt, c.output = &chunk.Usage.PromptTokens, &chunk.Usage.CompletionTokens
	}
}

func (c *callState) finish(callerGone bool) {
	c.Duration = time.Since(c.Started)
	if !c.firstToken.IsZero() {
		ttft := c.firstToken.Sub(c.Started)
		c.TTFT = &ttft
	}
	if !c.Stream && c.body.Len() > 0 {
		var res struct {
			Usage *usage `json:"usage"`
		}
		if json.Unmarshal(c.body.Bytes(), &res) == nil && res.Usage != nil {
			c.prompt, c.output = &res.Usage.PromptTokens, &res.Usage.CompletionTokens
			if c.Endpoint == "embeddings" {
				c.output = nil
			}
		}
	}
	c.PromptTokens, c.OutputTokens = c.prompt, c.output
	if callerGone && !c.complete {
		c.callerGone = true
		if c.Error == "" {
			c.Error = "The caller hung up."
		}
	}
	if c.Status != 0 && c.Status != http.StatusOK && c.Error == "" && c.body.Len() > 0 {
		c.Error = upstreamMessage(c.body.Bytes())
	}
}

// upstreamMessage extracts the message from an OpenAI-style error answer.
func upstreamMessage(b []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return strings.TrimSpace(string(b[:min(len(b), 300)]))
}

// observer passes the model's answer through and lets the call look at it.
type observer struct {
	rc     io.ReadCloser
	c      *callState
	stream bool
}

func (o *observer) Read(p []byte) (int, error) {
	n, err := o.rc.Read(p)
	if n > 0 {
		o.c.observe(p[:n], o.stream)
	}
	if err == io.EOF {
		o.c.complete = true
	}
	return n, err
}

func (o *observer) Close() error { return o.rc.Close() }
