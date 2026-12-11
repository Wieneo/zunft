package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A real fetch sandbox in Docker (D99): the runner image downloads Go modules from the internet,
// as the agent's run couldn't, and sends what it wrote back to a worker on the host. Set
// ZUNFT_TEST_FETCH_IMAGE (e.g. zunft-runner:dev, from make runner-image) to run it; it needs
// Docker and the internet.
func TestFetchInDocker(t *testing.T) {
	image := os.Getenv("ZUNFT_TEST_FETCH_IMAGE")
	if image == "" {
		t.Skip("set ZUNFT_TEST_FETCH_IMAGE to run a fetch sandbox in Docker")
	}
	d, err := NewDocker(image, "", 2<<30, 2)
	if err != nil {
		t.Fatal(err)
	}
	d.FetchNetwork = "bridge"

	var (
		mu   sync.Mutex
		meta struct {
			ExitCode int    `json:"exitCode"`
			Output   string `json:"output"`
		}
		result []byte
	)
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer zft_live" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/fetch/v1/request":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"command": "go mod download -x 2>&1 | tail -5; go env GOMODCACHE",
				"files": []map[string]string{{"path": "go.mod", "content": "module demo\n\ngo 1.24\n\nrequire rsc.io/quote v1.5.2\n\n" +
					"require (\n\tgolang.org/x/text v0.0.0-20170915032832-14c0d48ead0c // indirect\n\trsc.io/sampler v1.3.0 // indirect\n)\n"}},
				"timeoutSeconds": 300,
			})
		case "/fetch/v1/result":
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(part)
				if part.FormName() == "meta" {
					_ = json.Unmarshal(b, &meta)
				} else {
					result = b
				}
			}
			w.WriteHeader(http.StatusNoContent)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	out, err := d.Fetch(t.Context(), FetchSpec{
		RequestID: uuid.New(), Token: "zft_live", Timeout: 5 * time.Minute,
		URL: "http://host.docker.internal:" + strings.TrimSpace(itoa(port)),
	})
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("exit %d, output:\n%s", meta.ExitCode, meta.Output)
	if meta.ExitCode != 0 || !strings.Contains(meta.Output, "/home/agent/go/pkg/mod") {
		t.Errorf("exit %d", meta.ExitCode)
	}
	gz, err := gzip.NewReader(bytes.NewReader(result))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	found := map[string]bool{}
	files := 0
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		files++
		found[h.Name] = true
	}
	t.Logf("%d entries, %d bytes", files, len(result))
	if out := os.Getenv("ZUNFT_TEST_FETCH_OUT"); out != "" {
		if err := os.WriteFile(out, result, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"home/go/pkg/mod/rsc.io/quote@v1.5.2/quote.go", "home/go/pkg/mod/cache/download/rsc.io/quote/@v/v1.5.2.zip"} {
		if !found[want] {
			t.Errorf("%s isn't in the result", want)
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
