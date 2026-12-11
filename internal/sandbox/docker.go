package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Docker runs each run in its own container from the run image, on a network without
// internet. Its only way out is the gateway on that network, which forwards to Zunft's
// internal port. For laptops and single hosts; Kubernetes Jobs follow for clusters.
type Docker struct {
	Client  *client.Client
	Image   string // e.g. zunft-runner:dev
	Network string // a Docker network created with --internal
	// FetchNetwork is a network with internet that fetch sandboxes join (D99), besides Network
	// to reach Zunft; e.g. Docker's default "bridge".
	FetchNetwork string
	Memory       int64 // bytes
	// Probe is the public address the runner must not reach (its isolation check).
	Probe string
	CPUs  float64
}

func NewDocker(image, network string, memory int64, cpus float64) (*Docker, error) {
	opts := []client.Opt{client.FromEnv}
	if os.Getenv("DOCKER_HOST") == "" {
		if sock := findSocket(); sock != "" {
			opts = append(opts, client.WithHost("unix://"+sock))
		}
	}
	c, err := client.New(opts...)
	if err != nil {
		return nil, err
	}
	return &Docker{Client: c, Image: image, Network: network, Memory: memory, CPUs: cpus}, nil
}

// findSocket finds the Docker socket when DOCKER_HOST isn't set: the standard place, then
// where Docker Desktop, Colima and OrbStack put it (the docker command finds those through
// its contexts, which the library doesn't read).
func findSocket() string {
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		"/var/run/docker.sock",
		filepath.Join(home, ".docker", "run", "docker.sock"),
		filepath.Join(home, ".colima", "default", "docker.sock"),
		filepath.Join(home, ".orbstack", "run", "docker.sock"),
	} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return ""
}

func (*Docker) Name() string { return "docker" }

func (d *Docker) Run(ctx context.Context, s Spec) (string, error) {
	pids := int64(512)
	created, err := d.Client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: "zunft-run-" + s.RunID.String()[:8],
		Config: &container.Config{
			Image: d.Image,
			Env: []string{
				"ZUNFT_RUN_TOKEN=" + s.Token, "ZUNFT_RUN_URL=" + s.URL, "ZUNFT_RUN_GIT_URL=" + s.GitURL,
				"ZUNFT_RUN_DIR=/home/agent/work", "ZUNFT_RUN_ISOLATION_PROBE=" + d.Probe,
			},
			Labels: map[string]string{"zunft.run": s.RunID.String()},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode(d.Network),
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			Resources:   container.Resources{Memory: d.Memory, NanoCPUs: int64(d.CPUs * 1e9), PidsLimit: &pids},
		},
	})
	if err != nil {
		return "", fmt.Errorf("create the run's container: %w", err)
	}
	return d.runContainer(ctx, created.ID, "run")
}

// program is what runs in a container of each kind.
var program = map[string]string{"run": "runner", "fetch": "fetch command"}

// runContainer starts a created container, waits until it ends or ctx is done (which stops it),
// returns the end of its output, and removes it.
func (d *Docker) runContainer(ctx context.Context, id, what string, networks ...string) (string, error) {
	defer func() {
		// Remove it even when ctx is done: a stopped run leaves nothing behind.
		rmCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = d.Client.ContainerRemove(rmCtx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	}()

	for _, n := range networks {
		if _, err := d.Client.NetworkConnect(ctx, n, client.NetworkConnectOptions{Container: id}); err != nil {
			return "", fmt.Errorf("connect the %s's container to %s: %w", what, n, err)
		}
	}
	if _, err := d.Client.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return "", fmt.Errorf("start the %s's container: %w", what, err)
	}
	wait := d.Client.ContainerWait(context.WithoutCancel(ctx), id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})

	var exit int64
	var runErr error
	select {
	case res := <-wait.Result:
		exit = res.StatusCode
	case err := <-wait.Error:
		runErr = err
	case <-ctx.Done():
		timeout := 10
		stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, _ = d.Client.ContainerStop(stopCtx, id, client.ContainerStopOptions{Timeout: &timeout})
		cancel()
		runErr = errors.Join(ctx.Err(), errors.New("stopped"))
	}

	out := d.logs(id)
	if runErr != nil {
		return out, runErr
	}
	if exit != 0 {
		return out, fmt.Errorf("the %s exited with %d", program[what], exit)
	}
	return out, nil
}

// logs returns the end of the container's output.
func (d *Docker) logs(id string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc, err := d.Client.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: "200"})
	if err != nil {
		return ""
	}
	defer rc.Close()
	var buf bytes.Buffer
	if _, err := stdcopy.StdCopy(&buf, &buf, io.LimitReader(rc, 1<<20)); err != nil {
		return ""
	}
	return tail(buf.String())
}
