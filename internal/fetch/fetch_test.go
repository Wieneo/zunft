package fetch

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func key(c byte) string { return strings.Repeat(string(c), 64) }

// The store keeps results by key within its limit, dropping the least recently used.
func TestStore(t *testing.T) {
	s := &Store{Dir: t.TempDir(), MaxBytes: 25}
	if _, err := s.Save("../escape", strings.NewReader("x"), 100); err == nil {
		t.Error("saved under a name that isn't a key")
	}
	if _, err := s.Save(key('a'), strings.NewReader(strings.Repeat("x", 11)), 10); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	if s.Has(key('a')) {
		t.Error("kept a result over the limit")
	}
	for _, k := range []byte{'a', 'b'} {
		if _, err := s.Save(key(k), strings.NewReader("0123456789"), 100); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// a was used since, so b is the least recently used when c comes.
	f, n, err := s.Open(key('a'))
	if err != nil || n != 10 {
		t.Fatal(n, err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "0123456789" {
		t.Errorf("read %q", b)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := s.Save(key('c'), strings.NewReader("0123456789"), 100); err != nil {
		t.Fatal(err)
	}
	if !s.Has(key('a')) || s.Has(key('b')) || !s.Has(key('c')) {
		t.Errorf("kept a %v, b %v, c %v", s.Has(key('a')), s.Has(key('b')), s.Has(key('c')))
	}
	entries, _ := os.ReadDir(s.Dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".incoming") {
			t.Errorf("left %s behind", e.Name())
		}
	}
}
