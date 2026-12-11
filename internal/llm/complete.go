package llm

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
)

// Complete makes a chat call for one of Zunft's own services, in process: through the same gate,
// with the same record, as calls over HTTP. It returns the answer's body; an error if the model
// didn't answer with 200.
func (p *Proxy) Complete(ctx context.Context, caller Caller, request []byte) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(request))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	w := &recorder{header: http.Header{}, status: http.StatusOK}
	p.forward(w, r, caller, "chat")
	if w.status != http.StatusOK {
		return nil, fmt.Errorf("model call: %d: %s", w.status, strings.TrimSpace(upstreamMessage(w.body.Bytes())))
	}
	return w.body.Bytes(), nil
}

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
