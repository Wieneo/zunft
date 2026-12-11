package runner

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestIsolated(t *testing.T) {
	// Reachable the whole time: not a sandbox.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := Isolated(t.Context(), l.Addr().String(), 1500*time.Millisecond); err == nil || !strings.Contains(err.Error(), "reaches the internet") {
		t.Errorf("reachable probe: %v", err)
	}

	// Unreachable: isolated, at once.
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := closed.Addr().String()
	_ = closed.Close()
	start := time.Now()
	if err := Isolated(t.Context(), addr, 10*time.Second); err != nil || time.Since(start) > time.Second {
		t.Errorf("unreachable probe: %v after %s", err, time.Since(start))
	}

	// Reachable at first, then not (a policy engine catching up with a new pod): it waits.
	late, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		time.Sleep(1200 * time.Millisecond)
		_ = late.Close()
	}()
	if err := Isolated(t.Context(), late.Addr().String(), 10*time.Second); err != nil {
		t.Errorf("probe that becomes unreachable: %v", err)
	}
}
