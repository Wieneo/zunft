package sandbox_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/moby/moby/client"

	"zunft/internal/sandbox"
)

// The runner in its container, without any network: it can't reach Zunft, says so and exits,
// and the container is gone afterwards. Needs Docker and the run image (make runner-image).
func TestDockerRunsAndCleansUp(t *testing.T) {
	d, err := sandbox.NewDocker("zunft-runner:dev", "none", 256<<20, 0.5)
	if err != nil {
		t.Skip("no Docker:", err)
	}
	if _, err := d.Client.Ping(t.Context(), client.PingOptions{}); err != nil {
		t.Skip("no Docker:", err)
	}
	if _, err := d.Client.ImageInspect(t.Context(), d.Image); err != nil {
		t.Skip("no run image; make runner-image")
	}
	id := uuid.New()
	out, err := d.Run(t.Context(), sandbox.Spec{RunID: id, Token: "zrt_test", URL: "http://zunft.invalid:8071", GitURL: "http://zunft.invalid:8071"})
	if err == nil || !strings.Contains(err.Error(), "exited with") {
		t.Fatalf("Run: %v, want the runner's exit code", err)
	}
	if !strings.Contains(out, "zunft.invalid") {
		t.Errorf("output should say what the runner couldn't reach: %q", out)
	}
	left, err := d.Client.ContainerList(t.Context(), client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("label", "zunft.run="+id.String())})
	if err != nil {
		t.Fatal(err)
	}
	if len(left.Items) != 0 {
		t.Errorf("%d containers left behind", len(left.Items))
	}
}
