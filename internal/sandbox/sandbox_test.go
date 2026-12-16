package sandbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/sandbox"
)

// script writes a shell script that stands in for `zunft run`.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "zunft")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProcessKeepsZunftsSecretsAway(t *testing.T) {
	t.Setenv("ZUNFT_LLM_API_KEY", "sk-very-secret")
	t.Setenv("ZUNFT_MEM0_TOKEN", "mem0-secret")
	t.Setenv("ZUNFT_OIDC_CLIENT_SECRET", "oidc-secret")
	out := filepath.Join(t.TempDir(), "env")
	p := sandbox.Process{Exe: script(t, "env > "+out+"\n"), OpenCode: "opencode"}
	if _, err := p.Run(t.Context(), sandbox.Spec{RunID: uuid.New(), Token: "zrt_x", URL: "http://zunft:8071", GitURL: "http://zunft:8071"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	env := string(b)
	for _, want := range []string{"ZUNFT_RUN_TOKEN=zrt_x", "ZUNFT_RUN_URL=http://zunft:8071", "PATH="} {
		if !strings.Contains(env, want) {
			t.Errorf("the runner lacks %s", want)
		}
	}
	for _, secret := range []string{"sk-very-secret", "mem0-secret", "oidc-secret"} {
		if strings.Contains(env, secret) {
			t.Errorf("the runner's environment contains %s", secret)
		}
	}
}

func TestProcessStopsWithItsChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child")
	// The runner starts a child (like the harness, or a command of the agent) and waits.
	p := sandbox.Process{Exe: script(t, "sleep 300 &\necho $! > "+pidFile+"\nwait\n")}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := p.Run(ctx, sandbox.Spec{}); err == nil {
		t.Fatal("a stopped run must report an error")
	}
	if time.Since(start) > 15*time.Second {
		t.Fatal("stopping took too long")
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(b))
	// The child must be gone too: signal 0 checks whether it still exists.
	time.Sleep(200 * time.Millisecond)
	if proc, err := os.FindProcess(atoi(t, pid)); err == nil && proc.Signal(nil) == nil {
		_ = proc.Kill()
		t.Errorf("the runner's child %s survived", pid)
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			t.Fatalf("not a pid: %q", s)
		}
		n = n*10 + int(r-'0')
	}
	return n
}
