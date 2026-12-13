package llm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Complete makes a chat call for one of Zunft's own services, in process: through the same gate,
// with the same record, as calls over HTTP. It returns the answer's body; an error if the model
// didn't answer with 200.
func (p *Proxy) Complete(ctx context.Context, caller Caller, request []byte) ([]byte, error) {
	w := &recorder{header: http.Header{}, status: http.StatusOK}
	if err := p.Serve(ctx, caller, request, w); err != nil {
		return nil, err
	}
	if w.status != http.StatusOK {
		return nil, fmt.Errorf("model call: %d: %s", w.status, strings.TrimSpace(upstreamMessage(w.body.Bytes())))
	}
	return w.body.Bytes(), nil
}

// Serve makes a chat call in process and writes the model's answer to w as it comes: its status,
// then its body, streamed if the request asks for a stream. It's the call Complete makes, for a
// caller that reads the answer while it's written (the chat, D116). An error means the call
// couldn't be made at all; what the model answered, errors included, is in w.
func (p *Proxy) Serve(ctx context.Context, caller Caller, request []byte, w http.ResponseWriter) (err error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(request))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	// When the caller's own client hangs up mid-stream, the reverse proxy aborts with a panic
	// meant for an HTTP server. Here it's the end of the call, which the caller sees in ctx.
	defer func() {
		if v := recover(); v != nil {
			if v != http.ErrAbortHandler {
				panic(v)
			}
			if err = context.Cause(ctx); err == nil {
				err = errors.New("the model's answer broke off")
			}
		}
	}()
	p.forward(w, r, caller, "chat")
	return nil
}

// Chat answers a chat call that arrived over HTTP for a caller the proxy didn't authenticate
// itself: a person's, on Zunft's model endpoint (D116). The request passes through as it is,
// except for what every call gets (the model's name, usage in streams).
func (p *Proxy) Chat(w http.ResponseWriter, r *http.Request, caller Caller) {
	p.forward(w, r, caller, "chat")
}

// ChatModel is the chat model's name as configured, "" without one.
func (p *Proxy) ChatModel() string { return p.cfg.Model }

// recorder is the response writer of an in-process call.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }
func (r *recorder) WriteHeader(status int)      { r.status = status }
func (r *recorder) Flush()                      {}
