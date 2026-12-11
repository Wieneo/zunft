package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Engine stores and searches memory text. Zunft's own table decides who sees an entry and
// whether it was reviewed; the engine only knows text and IDs.
type Engine interface {
	// Add stores text and returns the facts it kept. Mem0 may split or rephrase the text into
	// several facts, or keep none; with Verbatim it stores the text as it is.
	Add(ctx context.Context, text string, opts AddOptions) ([]Fact, error)
	// Search returns the best matches for the query, best first.
	Search(ctx context.Context, query string, limit int) ([]Hit, error)
	Update(ctx context.Context, engineID, text string) error
	// Delete removes a fact; deleting an unknown fact is not an error.
	Delete(ctx context.Context, engineID string) error
}

type AddOptions struct {
	// Verbatim stores the text as one fact, without extraction by the model.
	Verbatim bool
	// Group is the set of facts new text is compared with, to avoid duplicates: one per
	// scope, and per person for personal memory. See groupOf.
	Group string
}

type Fact struct {
	EngineID string
	Text     string
}

type Hit struct {
	EngineID string
	Score    float64
}

// groupOf names the engine group for a scope, e.g. "team", "repo:billing-api" or
// "personal:<user id>". Nobody's text is deduplicated against another scope's facts.
func groupOf(scope Scope, ref, owner string) string {
	switch scope {
	case Personal:
		return "personal:" + owner
	case Repo:
		return "repo:" + strings.Join(strings.Fields(ref), "-")
	default:
		return string(scope)
	}
}

// Mem0Engine talks to Zunft's Mem0 service (mem0/app.py): Mem0 with Zunft's Postgres as its
// vector store, behind a small HTTP API that only Zunft may call.
type Mem0Engine struct {
	base  string
	token string
	http  *http.Client
}

// NewMem0Engine returns a client for the Mem0 service at baseURL. Adding text can take a
// while: the model extracts facts from it.
func NewMem0Engine(baseURL, token string) *Mem0Engine {
	return &Mem0Engine{
		base:  strings.TrimRight(baseURL, "/"),
		token: token,
		http:  &http.Client{Timeout: 3 * time.Minute},
	}
}

func (e *Mem0Engine) Add(ctx context.Context, text string, opts AddOptions) ([]Fact, error) {
	var out struct {
		Facts []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"facts"`
	}
	in := map[string]any{"text": text, "group": opts.Group, "verbatim": opts.Verbatim}
	if err := e.call(ctx, http.MethodPost, "/v1/facts", in, &out); err != nil {
		return nil, err
	}
	facts := make([]Fact, len(out.Facts))
	for i, f := range out.Facts {
		facts[i] = Fact{EngineID: f.ID, Text: f.Text}
	}
	return facts, nil
}

func (e *Mem0Engine) Search(ctx context.Context, query string, limit int) ([]Hit, error) {
	var out struct {
		Hits []struct {
			ID    string  `json:"id"`
			Score float64 `json:"score"`
		} `json:"hits"`
	}
	if err := e.call(ctx, http.MethodPost, "/v1/search", map[string]any{"query": query, "limit": min(limit, 200)}, &out); err != nil {
		return nil, err
	}
	hits := make([]Hit, len(out.Hits))
	for i, h := range out.Hits {
		hits[i] = Hit{EngineID: h.ID, Score: h.Score}
	}
	return hits, nil
}

func (e *Mem0Engine) Update(ctx context.Context, engineID, text string) error {
	return e.call(ctx, http.MethodPut, "/v1/facts/"+url.PathEscape(engineID), map[string]any{"text": text}, nil)
}

func (e *Mem0Engine) Delete(ctx context.Context, engineID string) error {
	return e.call(ctx, http.MethodDelete, "/v1/facts/"+url.PathEscape(engineID), nil, nil)
}

// Healthy reports whether the Mem0 service answers.
func (e *Mem0Engine) Healthy(ctx context.Context) error {
	return e.call(ctx, http.MethodGet, "/healthz", nil, nil)
}

func (e *Mem0Engine) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := e.http.Do(req)
	if err != nil {
		return fmt.Errorf("mem0: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		var e struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(msg, &e) == nil && e.Detail != "" {
			msg = []byte(e.Detail) // Mem0 says why (an embedding model's error, a vector size)
		}
		return fmt.Errorf("mem0: %s %s: %s: %s", method, path, res.Status, bytes.TrimSpace(msg))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}
