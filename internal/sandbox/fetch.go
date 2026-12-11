package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Fetch sandboxes (D99) run `zunft fetch` for one dependency request: the runner image, the
// same limits as a run, but a network that reaches the internet, and none of the repository's
// code. They reach Zunft only to read their request and send their result.

// FetchSpec is what a fetch sandbox needs to start.
type FetchSpec struct {
	RequestID uuid.UUID
	Token     string
	URL       string // the worker's internal address, as the sandbox reaches it
	// Timeout bounds the whole sandbox; the command's own limit is a little shorter.
	Timeout time.Duration
}

// Fetcher is a backend that runs fetch sandboxes.
type Fetcher interface {
	// Fetch starts the fetch sandbox and waits until it ends, or ctx is done (which stops it). It
	// returns the sandbox's output, shortened.
	Fetch(ctx context.Context, f FetchSpec) (string, error)
}

func fetchEnv(f FetchSpec) []string {
	return []string{"ZUNFT_FETCH_TOKEN=" + f.Token, "ZUNFT_FETCH_URL=" + f.URL}
}

// Fetch runs `zunft fetch` on this machine, with a home directory of its own. For development
// only: like the process backend's runs, it isn't isolated.
func (p Process) Fetch(ctx context.Context, f FetchSpec) (string, error) {
	home, err := os.MkdirTemp("", "zunft-fetch-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	cmd := exec.Command(p.Exe, "fetch")
	env := append(fetchEnv(f), "HOME="+home)
	for _, k := range passEnv {
		if v, ok := os.LookupEnv(k); ok && k != "HOME" {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return tail(out.String()), err
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return tail(out.String()), errors.Join(ctx.Err(), errors.New("stopped"))
	}
}

// Fetch runs the fetch sandbox as a container on FetchNetwork, which reaches the internet, and
// on the runs' network, whose gateway leads to Zunft.
func (d *Docker) Fetch(ctx context.Context, f FetchSpec) (string, error) {
	if d.FetchNetwork == "" {
		return "", errors.New("no network for fetch sandboxes (ZUNFT_FETCH_DOCKER_NETWORK)")
	}
	pids := int64(512)
	created, err := d.Client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: "zunft-fetch-" + f.RequestID.String()[:8],
		Config: &container.Config{
			Image:      d.Image,
			Entrypoint: []string{"zunft", "fetch"},
			Env:        fetchEnv(f),
			Labels:     map[string]string{"zunft.fetch": f.RequestID.String()},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode(d.FetchNetwork),
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			Resources:   container.Resources{Memory: d.Memory, NanoCPUs: int64(d.CPUs * 1e9), PidsLimit: &pids},
		},
	})
	if err != nil {
		return "", fmt.Errorf("create the fetch's container: %w", err)
	}
	var also []string
	if d.Network != "" && d.Network != d.FetchNetwork {
		also = append(also, d.Network)
	}
	return d.runContainer(ctx, created.ID, "fetch", also...)
}

var (
	_ Fetcher = Process{}
	_ Fetcher = (*Docker)(nil)
	_ Fetcher = (*Kubernetes)(nil)
)
