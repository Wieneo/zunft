// Package sandbox starts runs. A backend runs `zunft run` for one run and waits until it ends.
// Backends: process (the runner on this machine, for development); Docker and Kubernetes
// Jobs follow.
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// Spec is what a run needs to start.
type Spec struct {
	RunID  uuid.UUID
	Token  string
	URL    string // the server's internal address
	GitURL string // the worker's internal address
}

type Backend interface {
	// Run starts the runner and waits until it ends, or ctx is done (which stops it). It
	// returns the runner's output, shortened.
	Run(ctx context.Context, s Spec) (string, error)
	Name() string
}

// Resumable is a backend whose runs outlive the worker that started them (Kubernetes): when that
// worker stops or dies, another worker, or the same one restarted, waits for the run instead.
type Resumable interface {
	Backend
	// Start launches the run; one launched already is fine.
	Start(ctx context.Context, s Spec, deadline time.Time) error
	// Wait waits until the run ends and returns the runner's output, shortened. When ctx is done
	// first, it returns ctx's error and the run goes on.
	Wait(ctx context.Context, runID uuid.UUID) (string, error)
	// Stop removes the run; one gone already is fine.
	Stop(runID uuid.UUID)
}

// Process runs `zunft run` as a child process on this machine. Only for development: there
// is no isolation from the machine or the network.
type Process struct {
	Exe      string // the zunft binary
	OpenCode string // the opencode binary
}

func (Process) Name() string { return "process" }

// passEnv are the only variables of Zunft's own environment the runner gets. Everything else
// (the model key, Mem0's token, the SSO secret, …) stays out of reach of the agent's shell.
var passEnv = []string{"PATH", "HOME", "USER", "LANG", "LC_ALL", "TMPDIR", "TERM", "SSL_CERT_FILE", "SSL_CERT_DIR", "GOPATH", "GOMODCACHE", "GOCACHE"}

func (p Process) Run(ctx context.Context, s Spec) (string, error) {
	cmd := exec.Command(p.Exe, "run")
	env := []string{
		"ZUNFT_RUN_TOKEN=" + s.Token, "ZUNFT_RUN_URL=" + s.URL, "ZUNFT_RUN_GIT_URL=" + s.GitURL,
		"ZUNFT_RUN_OPENCODE=" + p.OpenCode,
	}
	for _, k := range passEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	// Its own process group, so stopping it also stops the harness and anything the agent
	// started in its shell.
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
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
		return tail(out.String()), errors.Join(ctx.Err(), errors.New("stopped"))
	}
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4000 {
		return "…" + s[len(s)-4000:]
	}
	return s
}
