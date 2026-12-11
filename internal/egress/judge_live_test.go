package egress_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"

	"zunft/internal/egress"
)

// TestJudgeLive asks a real model whether texts with ordinary-word names of ours are publishable
// (D79), e.g. the local Ollama:
//
//	ZUNFT_TEST_LLM_URL=http://localhost:11434/v1 ZUNFT_TEST_LLM_MODEL=qwen3.5:4b ZUNFT_TEST_LLM_EFFORT=none go test ./internal/egress -run JudgeLive -v
//
// It reports the verdicts; a small model's mistakes are logged, not failed.
func TestJudgeLive(t *testing.T) {
	url, model := os.Getenv("ZUNFT_TEST_LLM_URL"), os.Getenv("ZUNFT_TEST_LLM_MODEL")
	if url == "" {
		t.Skip("set ZUNFT_TEST_LLM_URL and ZUNFT_TEST_LLM_MODEL to run against a model")
	}
	judge := egress.NewJudge(func(ctx context.Context, req []byte) ([]byte, error) {
		var body map[string]any
		_ = json.Unmarshal(req, &body)
		body["model"] = model
		b, _ := json.Marshal(body)
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/chat/completions", bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		r.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%d: %s", res.StatusCode, out)
		}
		return out, err
	}, os.Getenv("ZUNFT_TEST_LLM_EFFORT"))
	ledger := egress.Term{Text: "Ledger", Source: "jira", Ordinary: true}
	payments := egress.Term{Text: "Payments", Source: "jira", Ordinary: true}
	hello := egress.Term{Text: "hello-world-service", Source: "repository", Ordinary: true}
	wrong := 0
	for _, tc := range []struct {
		text string
		ours []egress.Term
		want bool
	}{
		{"double-entry ledger schema design", []egress.Term{ledger}, true},
		{"immutable ledger append-only table postgres", []egress.Term{ledger}, true},
		{"stripe payments webhook signature verification", []egress.Term{payments}, true},
		{"hello world service in go net/http", []egress.Term{hello}, true},
		{"why does our Ledger lag behind after deploys", []egress.Term{ledger}, false},
		{"Ledger component posting lag alert 300 seconds Payments team", []egress.Term{ledger, payments}, false},
		{"our hello world service returns 502 behind the ingress", []egress.Term{hello}, false},
	} {
		ok, reason, err := judge(t.Context(), tc.text, tc.ours)
		if err != nil {
			t.Fatalf("%q: %v", tc.text, err)
		}
		mark := "ok   "
		if ok != tc.want {
			mark, wrong = "WRONG", wrong+1
		}
		t.Logf("%s publishable=%v %q: %s", mark, ok, tc.text, reason)
	}
	t.Logf("%d of 7 wrong", wrong)
}
