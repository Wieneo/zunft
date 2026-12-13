package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// MissingModels asks the model endpoint which models it serves (GET /models, which Ollama,
// LiteLLM and vLLM answer) and returns those of want it doesn't list. Ollama lists a model
// pulled without a tag as name:latest, which the bare name also calls.
func MissingModels(ctx context.Context, upstream, apiKey string, want ...string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(upstream, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /models: %s", res.Status)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("GET /models: %w", err)
	}
	served := map[string]bool{}
	for _, m := range list.Data {
		served[m.ID] = true
		served[strings.TrimSuffix(m.ID, ":latest")] = true
	}
	var missing []string
	for _, w := range want {
		if w != "" && !served[w] {
			missing = append(missing, w)
		}
	}
	return missing, nil
}
