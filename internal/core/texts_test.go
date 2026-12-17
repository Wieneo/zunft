package core

import (
	"strings"
	"testing"
)

func TestTooLong(t *testing.T) {
	if _, long := TooLong("summary", strings.Repeat("ä", 800), 800); long {
		t.Error("800 characters outside ASCII count as 800, not as their bytes")
	}
	msg, long := TooLong("summary", strings.Repeat("a", 1340), 800)
	if !long || msg != "summary is 1340 characters; at most 800" {
		t.Errorf("got %q, %v", msg, long)
	}
}
