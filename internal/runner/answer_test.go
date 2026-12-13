package runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type reviewArgs struct {
	Verdict string `json:"verdict"`
	Summary string `json:"summary"`
}

// tools is Zunft's MCP server for one run, as far as the runner calls it: a submit tool that
// refuses a verdict it doesn't know, behind the run's token, and the notes the runner leaves.
type tools struct {
	mu     sync.Mutex
	calls  []reviewArgs
	notes  []string
	tokens []string
}

func (z *tools) serve(t *testing.T) *httptest.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "zunft", Version: "test"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "submit_review", Description: "Submit the review."},
		func(_ context.Context, _ *mcp.CallToolRequest, in reviewArgs) (*mcp.CallToolResult, struct{}, error) {
			z.mu.Lock()
			defer z.mu.Unlock()
			if in.Verdict != "approve" && in.Verdict != "comment" {
				return nil, struct{}{}, errors.New("verdict must be approve or comment")
			}
			z.calls = append(z.calls, in)
			return nil, struct{}{}, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{DisableLocalhostProtection: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/run/mcp", func(w http.ResponseWriter, r *http.Request) {
		z.mu.Lock()
		z.tokens = append(z.tokens, r.Header.Get("Authorization"))
		z.mu.Unlock()
		h.ServeHTTP(w, r)
	})
	mux.HandleFunc("/run/v1/notes", func(w http.ResponseWriter, r *http.Request) {
		var n struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&n)
		z.mu.Lock()
		z.notes = append(z.notes, n.Text)
		z.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// An agent that writes its submit tool's arguments as its answer, instead of calling the tool,
// has the call made for it (D115). The tool checks it like any call: what it refuses comes back
// for the reminder. Prose, and the reminder's own example, are left alone.
func TestAnswerIsSubmitted(t *testing.T) {
	z := &tools{}
	srv := z.serve(t)
	r := &runner{env: Env{Token: "zrt_x", URL: srv.URL}, http: &http.Client{Timeout: 5 * time.Second}, log: slog.Default()}
	b := Briefing{
		SubmitTool: "submit_review",
		Reminder:   `You haven't submitted your review yet. Call the mcp__zunft__submit_review tool now, once. Its arguments look like this: {"verdict": "comment", "summary": "What the change does."}.`,
	}
	ctx := t.Context()

	for name, answer := range map[string]string{
		"prose":       "Done.",
		"the example": "```json\n{\"verdict\": \"comment\", \"summary\": \"What the change does.\"}\n```",
		"prose first": `My review: {"verdict": "approve", "summary": "Renames hello to greet."}`,
	} {
		if ok, problem := r.submitAnswer(ctx, b, answer); ok || problem != "" {
			t.Errorf("%s: submitted %v, problem %q", name, ok, problem)
		}
	}
	if len(z.calls) != 0 {
		t.Fatalf("calls made for answers that aren't the tool's arguments: %+v", z.calls)
	}

	// The tool refuses it: the agent hears why.
	ok, problem := r.submitAnswer(ctx, b, `{"verdict": "lgtm", "summary": "Fine."}`)
	if ok || !strings.Contains(problem, "verdict must be approve or comment") {
		t.Errorf("a call the tool refuses: submitted %v, problem %q", ok, problem)
	}

	// The tool takes it.
	ok, problem = r.submitAnswer(ctx, b, "```json\n{\"verdict\": \"approve\", \"summary\": \"Renames hello to greet.\"}\n```")
	if !ok || problem != "" {
		t.Fatalf("the answer that is the tool's arguments: submitted %v, problem %q", ok, problem)
	}
	if len(z.calls) != 1 || z.calls[0] != (reviewArgs{Verdict: "approve", Summary: "Renames hello to greet."}) {
		t.Errorf("the call = %+v", z.calls)
	}
	for _, tok := range z.tokens {
		if tok != "Bearer zrt_x" {
			t.Errorf("a call without the run's token: %q", tok)
		}
	}
	notes := strings.Join(z.notes, "\n")
	for _, want := range []string{"the example from the reminder", "the tool refused it: verdict must be", "The runner made the call with them, and Zunft took it."} {
		if !strings.Contains(notes, want) {
			t.Errorf("the transcript lacks %q:\n%s", want, notes)
		}
	}

	// A kind without a submit tool named: nothing is tried.
	if ok, _ := r.submitAnswer(ctx, Briefing{}, `{"verdict": "approve"}`); ok {
		t.Error("submitted without knowing the tool")
	}
}
