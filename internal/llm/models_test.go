package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// The models an endpoint lists, as Ollama lists them: a model pulled without a tag is name:latest.
func TestMissingModelsAreTheOnesTheEndpointDoesntList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer key" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.5:4b"},{"id":"qwen3-embedding:latest"}]}`))
	}))
	defer srv.Close()

	missing, err := MissingModels(context.Background(), srv.URL+"/v1/", "key", "qwen3.5:4b", "qwen3-embedding", "qwen-27b", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(missing, []string{"qwen-27b"}) {
		t.Errorf("missing %q", missing)
	}

	if _, err := MissingModels(context.Background(), srv.URL+"/v1", "wrong", "qwen3.5:4b"); err == nil {
		t.Error("a refused key is no error")
	}
}
