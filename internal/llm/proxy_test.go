package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// calls collects what the proxy records.
type calls chan Call

func (c calls) Record(call Call) { c <- call }

const mem0Token = "mem0-secret"

// testLimiter lets every call through and keeps the outcomes it is told.
// testLimiter grants every call at once, or none when full: then a call waits until its
// caller gives up.
type testLimiter struct {
	samples chan Sample
	full    bool
}

func (l testLimiter) Acquire(ctx context.Context, _ Priority) (func(Sample), error) {
	if l.full {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return func(s Sample) { l.samples <- s }, nil
}

func (testLimiter) Limit() int { return 4 }

func newTestProxy(t *testing.T, upstream string, gate testLimiter) (*httptest.Server, calls) {
	t.Helper()
	if gate.samples == nil {
		gate.samples = make(chan Sample, 10)
	}
	rec := make(calls, 10)
	p, err := NewProxy(ProxyConfig{
		Upstream: upstream, APIKey: "zunft-litellm-key", Model: "qwen-27b", EmbeddingModel: "qwen-embed",
		TargetTTFT: 10 * time.Second, TargetRate: 15,
	}, gate, ServiceTokens(mem0Token, ""), rec, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.StripPrefix("/llm", p))
	t.Cleanup(srv.Close)
	return srv, rec
}

func post(t *testing.T, url, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestProxyRefusesUnknownCallers(t *testing.T) {
	srv, _ := newTestProxy(t, "fake", testLimiter{})
	for _, token := range []string{"", "wrong"} {
		if res := post(t, srv.URL+"/llm/v1/chat/completions", token, `{}`); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", token, res.StatusCode)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/llm/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+mem0Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), `"qwen-27b"`) || !strings.Contains(string(b), `"qwen-embed"`) {
		t.Errorf("models = %s", b)
	}
}

func TestProxyForwardsWithZunftsKeyAndModel(t *testing.T) {
	var seen struct {
		auth string
		body map[string]any
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("upstream path = %s", r.URL.Path)
		}
		seen.auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&seen.body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`)
	}))
	defer upstream.Close()
	srv, rec := newTestProxy(t, upstream.URL+"/v1", testLimiter{})

	res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token,
		`{"model":"gpt-anything","messages":[{"role":"user","content":"hi"}],"temperature":0,"response_format":{"type":"json_object"}}`)
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), `"content":"hi"`) {
		t.Fatalf("status %d, body %s", res.StatusCode, b)
	}
	if seen.auth != "Bearer zunft-litellm-key" {
		t.Errorf("upstream auth = %q, want Zunft's key, never the caller's token", seen.auth)
	}
	if seen.body["model"] != "qwen-27b" || seen.body["temperature"] != float64(0) || seen.body["response_format"] == nil {
		t.Errorf("upstream body = %v: the model must be Zunft's, the rest unchanged", seen.body)
	}
	c := <-rec
	if c.Caller.Name != "mem0" || c.Status != 200 || c.Stream || *c.PromptTokens != 12 || *c.OutputTokens != 3 || c.Slow {
		t.Errorf("recorded %+v", c)
	}
}

func TestProxyStreamsAndMeasures(t *testing.T) {
	release := make(chan struct{})
	var streamOptions any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		streamOptions = body["stream_options"]
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
		f.Flush()
		<-release // the rest only after the client saw the first token
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":2}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	srv, rec := newTestProxy(t, upstream.URL+"/v1", testLimiter{})

	res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	r := bufio.NewReader(res.Body)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended before the first token: %v", err)
		}
		if strings.Contains(line, `"Hel"`) {
			break // arrived while the upstream still holds the rest: streamed, not buffered
		}
	}
	close(release)
	rest, _ := io.ReadAll(r)
	if !strings.Contains(string(rest), "[DONE]") {
		t.Errorf("rest of the stream = %s", rest)
	}
	if m, _ := streamOptions.(map[string]any); m["include_usage"] != true {
		t.Errorf("stream_options = %v, want include_usage", streamOptions)
	}
	c := <-rec
	if !c.Stream || c.TTFT == nil || *c.TTFT > c.Duration || *c.PromptTokens != 40 || *c.OutputTokens != 2 {
		t.Errorf("recorded %+v", c)
	}
}

// The thinking a harness sends back goes to the model under the name the model's server streams
// it by, once an answer has shown that name (D118): OpenCode sends reasoning_content, Ollama reads
// reasoning.
func TestProxyGivesTheThinkingBackUnderTheServersName(t *testing.T) {
	var sent []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		sent = append(sent, msgs[1].(map[string]any))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"Hm.\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Done.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	srv, rec := newTestProxy(t, upstream.URL+"/v1", testLimiter{})

	request := `{"stream":true,"messages":[{"role":"user","content":"Go."},
		{"role":"assistant","content":"","reasoning_content":"List them first.","tool_calls":[{"id":"h1","type":"function","function":{"name":"ls","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"h1","content":"a.go"}]}`
	for range 2 {
		res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, request)
		_, _ = io.ReadAll(res.Body)
		<-rec
	}
	got := func(i int) string { return fmt.Sprintf("%v/%v", sent[i]["reasoning_content"], sent[i]["reasoning"]) }
	// The first call goes as it came: the server's name isn't known before an answer shows it.
	if got(0) != "List them first./<nil>" || got(1) != "<nil>/List them first." {
		t.Errorf("the model got %s, then %s", got(0), got(1))
	}
}

func TestThinkingAs(t *testing.T) {
	req := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "Go.", "reasoning_content": "not an answer's"},
		map[string]any{"role": "assistant", "reasoning_content": "Hm."},
		map[string]any{"role": "assistant", "reasoning_content": "old", "reasoning": "kept"},
	}}
	thinkingAs(req, "reasoning")
	b, _ := json.Marshal(req["messages"])
	want := `[{"content":"Go.","reasoning_content":"not an answer's","role":"user"},{"reasoning":"Hm.","role":"assistant"},{"reasoning":"kept","role":"assistant"}]`
	if string(b) != want {
		t.Errorf("got %s", b)
	}
	thinkingAs(req, "something else") // a name Zunft doesn't know changes nothing
	if b2, _ := json.Marshal(req["messages"]); string(b2) != want {
		t.Errorf("got %s", b2)
	}
}

func TestProxyCountsRateLimitsAsSlow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"Rate limit reached for key zunft"}}`)
	}))
	defer upstream.Close()
	gate := testLimiter{samples: make(chan Sample, 1)}
	srv, rec := newTestProxy(t, upstream.URL+"/v1", gate)

	res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, `{"messages":[]}`)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("status = %d, want the model's 429 passed through", res.StatusCode)
	}
	c := <-rec
	if !c.Slow || c.Error != "Rate limit reached for key zunft" {
		t.Errorf("recorded %+v", c)
	}
	if s := <-gate.samples; !s.Slow {
		t.Errorf("sample = %+v: a rate limit must count as slow, so the limit halves", s)
	}
}

func TestProxyUnreachableModel(t *testing.T) {
	srv, rec := newTestProxy(t, "http://127.0.0.1:1/v1", testLimiter{})
	res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, `{"messages":[]}`)
	if res.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", res.StatusCode)
	}
	if c := <-rec; c.Status != 0 || !c.Slow || c.Error == "" {
		t.Errorf("recorded %+v", c)
	}
}

func TestProxyWithoutModel(t *testing.T) {
	srv, _ := newTestProxy(t, "", testLimiter{})
	if res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, `{}`); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", res.StatusCode)
	}
}

func TestFakeModel(t *testing.T) {
	srv, rec := newTestProxy(t, "fake", testLimiter{})

	// A streamed chat answer, with usage.
	res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, `{"stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "Scripted") || !strings.Contains(string(b), "[DONE]") {
		t.Errorf("stream = %s", b)
	}
	if c := <-rec; c.TTFT == nil || c.OutputTokens == nil || *c.OutputTokens == 0 {
		t.Errorf("recorded %+v", c)
	}

	// Mem0's extraction keeps the new messages as one fact.
	prompt := "## Existing Memories\n[]\n\n## New Messages\nuser: billing-api is never deployed on Fridays\n\n## Observation Date\n2026-12-06"
	body, _ := json.Marshal(map[string]any{
		"response_format": map[string]string{"type": "json_object"},
		"messages": []map[string]string{
			{"role": "system", "content": "You are a Memory Extractor — a precise processor"},
			{"role": "user", "content": prompt},
		},
	})
	res = post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, string(body))
	var out struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if len(out.Choices) != 1 || out.Choices[0].Message.Content != `{"memory":[{"id":"0","text":"billing-api is never deployed on Fridays"}]}` {
		t.Errorf("extraction = %+v", out)
	}
	<-rec

	// Embeddings: texts that share words are closer than texts that don't.
	res = post(t, srv.URL+"/llm/v1/embeddings", mem0Token,
		`{"input":["billing deploys on Fridays","when does billing deploy on Friday","table-driven tests"],"dimensions":64}`)
	var emb struct {
		Data []struct{ Embedding []float64 } `json:"data"`
	}
	_ = json.NewDecoder(res.Body).Decode(&emb)
	if len(emb.Data) != 3 || len(emb.Data[0].Embedding) != 64 {
		t.Fatalf("embeddings = %d vectors", len(emb.Data))
	}
	dot := func(a, b []float64) (s float64) {
		for i := range a {
			s += a[i] * b[i]
		}
		return s
	}
	related, unrelated := dot(emb.Data[0].Embedding, emb.Data[1].Embedding), dot(emb.Data[0].Embedding, emb.Data[2].Embedding)
	if related <= unrelated {
		t.Errorf("similarity related %.2f <= unrelated %.2f", related, unrelated)
	}
	if c := <-rec; c.Endpoint != "embeddings" || c.OutputTokens != nil {
		t.Errorf("recorded %+v", c)
	}
}

// testRuns is a run as the proxy sees it: budget, charges, transcript.
type testRuns struct {
	budgetLeft bool
	charged    int
	input      []json.RawMessage
	output     json.RawMessage
	done       chan struct{} // closed after the first transcript
}

func (r *testRuns) BudgetLeft(context.Context, uuid.UUID) (bool, error)            { return r.budgetLeft, nil }
func (r *testRuns) Charge(_ context.Context, _ uuid.UUID, n int) error             { r.charged += n; return nil }
func (r *testRuns) ExtendDeadline(context.Context, uuid.UUID, time.Duration) error { return nil }
func (r *testRuns) Transcript(_ context.Context, _ uuid.UUID, in []json.RawMessage, out json.RawMessage) error {
	r.input, r.output = in, out
	close(r.done)
	return nil
}

func TestProxyServesRuns(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{
			`{"choices":[{"delta":{"role":"assistant","content":"Let me look."}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"view","arguments":"{\"pa"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"go.mod\"}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	runs := &testRuns{budgetLeft: true, done: make(chan struct{})}
	runID := uuid.New()
	p, err := NewProxy(ProxyConfig{Upstream: upstream.URL + "/v1", Model: "qwen", TargetTTFT: time.Minute, TargetRate: 1},
		testLimiter{samples: make(chan Sample, 4)},
		func(_ context.Context, token string) (Caller, bool) {
			return Caller{Kind: "run", Name: "qa", RunID: runID, Priority: PriorityReview}, token == "zrt_run"
		}, make(calls, 4), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	p.WithRuns(runs)
	srv := httptest.NewServer(http.StripPrefix("/llm", p))
	defer srv.Close()

	req := `{"stream":true,"messages":[
		{"role":"system","content":"You are QA."},{"role":"user","content":"Review it."},
		{"role":"assistant","content":"","tool_calls":[{"id":"call_0","type":"function","function":{"name":"bash","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"call_0","content":"ok"}]}`
	res := post(t, srv.URL+"/llm/v1/chat/completions", "zrt_run", req)
	_, _ = io.ReadAll(res.Body)
	res.Body.Close()
	// The proxy charges and records after the answer went back to the caller.
	select {
	case <-runs.done:
	case <-time.After(5 * time.Second):
		t.Fatal("no transcript")
	}
	// The answer in full, and of the prompt only the share that's new: the tool result after
	// the last answer, not the history sent before.
	if runs.charged <= 20 || runs.charged >= 60 {
		t.Errorf("charged %d tokens, want the 20 of the answer and a small share of the 100 of the prompt", runs.charged)
	}
	if len(runs.input) != 1 || !strings.Contains(string(runs.input[0]), `"tool_call_id":"call_0"`) {
		t.Errorf("new input = %s, want only the tool result after the last answer", runs.input)
	}
	var answer struct {
		Content   string `json:"content"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct{ Name, Arguments string }
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(runs.output, &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Content != "Let me look." || len(answer.ToolCalls) != 1 || answer.ToolCalls[0].Function.Arguments != `{"path":"go.mod"}` {
		t.Errorf("answer = %s", runs.output)
	}

	// An ended run, or one without budget, gets no more calls.
	runs.budgetLeft = false
	if res := post(t, srv.URL+"/llm/v1/chat/completions", "zrt_run", `{"messages":[]}`); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("status without budget = %d, want 429", res.StatusCode)
	}
}

// Zunft's own calls go through the same gate and record, in process.
func TestComplete(t *testing.T) {
	status := http.StatusOK
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusOK {
			fmt.Fprint(w, `{"error":{"message":"overloaded"}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"publishable\": true}"}}],"usage":{"prompt_tokens":40,"completion_tokens":5}}`)
	}))
	defer upstream.Close()
	gate := testLimiter{samples: make(chan Sample, 10)}
	rec := make(calls, 10)
	p, err := NewProxy(ProxyConfig{Upstream: upstream.URL + "/v1", Model: "qwen-27b", TargetTTFT: time.Minute, TargetRate: 1}, gate, ServiceTokens(mem0Token, ""), rec, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	caller := Caller{Kind: "service", Name: "egress-judge", Priority: PriorityReview}
	body, err := p.Complete(t.Context(), caller, []byte(`{"messages":[{"role":"user","content":"Text: go context"}]}`))
	if err != nil || !strings.Contains(string(body), "publishable") {
		t.Fatalf("Complete = %s, %v", body, err)
	}
	if c := <-rec; c.Caller.Name != "egress-judge" || *c.PromptTokens != 40 {
		t.Errorf("recorded %+v", c)
	}
	<-gate.samples // it went through the gate

	status = http.StatusServiceUnavailable
	if _, err := p.Complete(t.Context(), caller, []byte(`{"messages":[]}`)); err == nil || !strings.Contains(err.Error(), "overloaded") {
		t.Errorf("Complete with the model down: %v", err)
	}
}

// A client that hangs up mid-stream (a run that ends, a laptop that sleeps) makes ReverseProxy
// abort with http.ErrAbortHandler. The slot must still be released and the call recorded: a
// leaked slot blocks every later call once the limit is reached.
func TestProxyReleasesWhenTheClientHangsUp(t *testing.T) {
	gone := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
		f.Flush()
		<-gone
		// Keep streaming into the proxy, which now can't write to its client.
		for i := 0; i < 200; i++ {
			if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n"); err != nil {
				return
			}
			f.Flush()
			time.Sleep(10 * time.Millisecond)
		}
	}))
	defer upstream.Close()
	gate := testLimiter{samples: make(chan Sample, 1)}
	srv, rec := newTestProxy(t, upstream.URL+"/v1", gate)

	ctx, cancel := context.WithCancel(t.Context())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/llm/v1/chat/completions",
		strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+mem0Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); err != nil || !strings.Contains(line, "Hel") {
		t.Fatalf("first part: %q, %v", line, err)
	}
	cancel() // the client hangs up
	res.Body.Close()
	close(gone)

	select {
	case <-gate.samples:
	case <-time.After(5 * time.Second):
		t.Fatal("the slot wasn't released after the client hung up")
	}
	select {
	case <-rec:
	case <-time.After(5 * time.Second):
		t.Fatal("the call wasn't recorded after the client hung up")
	}
}

func TestProxyRecordsCallersThatGiveUpWaiting(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("a call without a slot must not reach the model")
	}))
	defer upstream.Close()
	srv, rec := newTestProxy(t, upstream.URL+"/v1", testLimiter{full: true})

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/llm/v1/chat/completions",
		strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+mem0Token)
	if res, err := http.DefaultClient.Do(req); err == nil {
		res.Body.Close()
		t.Fatal("the request should time out while it waits")
	}
	select {
	case c := <-rec:
		if c.Status != 0 || c.QueueWait < 250*time.Millisecond || !strings.Contains(c.Error, "gave up after") || c.Started.IsZero() {
			t.Errorf("call = %+v", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a caller that gave up waiting wasn't recorded")
	}
}

func TestNewPromptTokens(t *testing.T) {
	first := []byte(`{"messages":[{"role":"system","content":"You are QA."},{"role":"user","content":"Review it."}]}`)
	if got := newPromptTokens(first, 100, true); got != 100 {
		t.Errorf("first call: %d, want the whole prompt", got)
	}
	later := []byte(`{"messages":[{"role":"system","content":"You are QA, and here is a long briefing about the repository."},` +
		`{"role":"user","content":"Review it."},{"role":"assistant","content":"Looking."},{"role":"tool","content":"ok"}]}`)
	if got := newPromptTokens(later, 100, true); got < 1 || got > 25 {
		t.Errorf("later call: %d, want a small share", got)
	}
	if got := newPromptTokens(later, 100, false); got != 100 {
		t.Errorf("not a chat call: %d, want all of it", got)
	}
	if got := newPromptTokens([]byte(`not json`), 100, true); got != 100 {
		t.Errorf("unreadable request: %d, want all of it", got)
	}
}

// A person's call (the chat, a harness on Zunft's model endpoint, D116) takes no slot: it goes
// through with the gate full, leaves the limit alone, and is recorded as a call that didn't wait.
func TestAPersonsCallPassesTheGate(t *testing.T) {
	gate := testLimiter{samples: make(chan Sample, 10), full: true}
	rec := make(calls, 10)
	p, err := NewProxy(ProxyConfig{Upstream: "fake", Model: "qwen-27b", TargetTTFT: time.Minute, TargetRate: 1}, gate, ServiceTokens(mem0Token, ""), rec, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	person := Caller{Kind: "person", Name: "harness", Ungated: true}
	if person.PriorityLabel() != "none" || (Caller{Priority: PriorityReview}).PriorityLabel() != "review" {
		t.Errorf("priority labels: %s", person.PriorityLabel())
	}

	// In process, streamed into the caller's writer as it comes.
	w := httptest.NewRecorder()
	if err := p.Serve(t.Context(), person, []byte(`{"stream":true,"messages":[{"role":"user","content":"hello"}]}`), w); err != nil {
		t.Fatal(err)
	}
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, "Scripted") || !strings.Contains(body, `"usage"`) {
		t.Errorf("Serve wrote %d %s", w.Code, body)
	}
	if c := <-rec; c.Caller.Label() != "person/harness" || c.QueueWait > time.Second || c.Status != http.StatusOK {
		t.Errorf("recorded %+v", c)
	}

	// Over HTTP, for a caller someone else authenticated.
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"zunft","messages":[{"role":"user","content":"hello"}]}`))
	p.Chat(w, r, person)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Scripted") {
		t.Errorf("Chat wrote %d %s", w.Code, w.Body.String())
	}
	<-rec
	select {
	case s := <-gate.samples:
		t.Errorf("a person's call moved the limit: %+v", s)
	default:
	}
	if p.ChatModel() != "qwen-27b" {
		t.Errorf("model = %s", p.ChatModel())
	}
}

// The fake model walks a tool loop: a rule with calls makes it call those tools in order, each
// once the one before has its result, while the request offers them, and answer after the last.
func TestFakeModelCallsATool(t *testing.T) {
	script := filepath.Join(t.TempDir(), "script.json")
	if err := os.WriteFile(script, []byte(`{"ttftMs":1,"tokensPerSecond":100000,"rules":[
		{"match":"(?i)retry","calls":[{"name":"zunft_search_memory","arguments":{"query":"retry"}},{"name":"view","arguments":{"path":"retry.go"}}],"reply":"It retries three times."}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fake, err := NewFake(script)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(body string) string {
		w := httptest.NewRecorder()
		fake.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)))
		return w.Body.String()
	}
	tools := `"tools":[{"type":"function","function":{"name":"zunft_search_memory"}}]`
	user := `{"role":"user","content":"How does retry work?"}`
	for _, stream := range []string{"true", "false"} {
		first := ask(`{"stream":` + stream + `,` + tools + `,"messages":[` + user + `]}`)
		if !strings.Contains(first, `"name":"zunft_search_memory"`) || !strings.Contains(first, `"finish_reason":"tool_calls"`) || !strings.Contains(first, `retry`) {
			t.Errorf("stream %s, first answer: %s", stream, first)
		}
		second := ask(`{"stream":` + stream + `,` + tools + `,"messages":[` + user + `,{"role":"assistant","content":""},{"role":"tool","content":"- three times"}]}`)
		// The second call is of a tool the request doesn't offer: the walk ends with the reply.
		if !strings.Contains(second, "three") || !strings.Contains(second, `"finish_reason":"stop"`) || strings.Contains(second, `"name"`) {
			t.Errorf("stream %s, second answer: %s", stream, second)
		}
		both := `"tools":[{"type":"function","function":{"name":"zunft_search_memory"}},{"type":"function","function":{"name":"view"}}]`
		next := ask(`{"stream":` + stream + `,` + both + `,"messages":[` + user + `,{"role":"assistant","content":""},{"role":"tool","content":"- three times"}]}`)
		if !strings.Contains(next, `"name":"view"`) || !strings.Contains(next, `"finish_reason":"tool_calls"`) {
			t.Errorf("stream %s, the next call: %s", stream, next)
		}
	}
	// Without the tool on offer, it answers at once.
	if plain := ask(`{"messages":[` + user + `]}`); !strings.Contains(plain, "It retries three times.") || strings.Contains(plain, "zunft_search_memory") {
		t.Errorf("without the tool: %s", plain)
	}
}

// The embeddings go to their own upstream with their own key when EmbeddingUpstream is
// set, and chat stays on Upstream: a provider that serves an embedding model but no chat
// model, or the other way around.
func TestProxySplitsEmbeddingsToTheirOwnUpstream(t *testing.T) {
	var chatKey, embKey string
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hi"}}]}`))
		chatKey = r.Header.Get("Authorization")
	}))
	defer chat.Close()
	emb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2]}]}`))
		embKey = r.Header.Get("Authorization")
	}))
	defer emb.Close()

	rec := make(calls, 2)
	p, err := NewProxy(ProxyConfig{
		Upstream: chat.URL, APIKey: "chat-key", Model: "qwen-27b",
		EmbeddingUpstream: emb.URL, EmbeddingAPIKey: "emb-key", EmbeddingModel: "jina-emb",
		TargetTTFT: 10 * time.Second, TargetRate: 15,
	}, testLimiter{samples: make(chan Sample, 2)}, ServiceTokens(mem0Token, ""), rec, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.StripPrefix("/llm", p))
	defer srv.Close()

	res := post(t, srv.URL+"/llm/v1/chat/completions", mem0Token, `{"messages":[{"role":"user","content":"hi"}]}`)
	_ = res.Body.Close()
	if want := "Bearer chat-key"; chatKey != want {
		t.Errorf("chat went to %q, upstream saw %q", srv.URL, chatKey)
	}
	res = post(t, srv.URL+"/llm/v1/embeddings", mem0Token, `{"input":["hi"]}`)
	_ = res.Body.Close()
	if want := "Bearer emb-key"; embKey != want {
		t.Errorf("embedding went to %q, upstream saw %q", emb.URL, embKey)
	}
	// The records land when each handler finishes, which can lag the client's response: read
	// both and check the set, not the order.
	seen := make(map[string]int)
	for range 2 {
		seen[(<-rec).Endpoint]++
	}
	if seen["chat"] != 1 || seen["embeddings"] != 1 {
		t.Errorf("recorded endpoints = %v, want one chat and one embeddings call", seen)
	}
}
