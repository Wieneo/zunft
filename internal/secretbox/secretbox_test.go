package secretbox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

func key() string {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return base64.StdEncoding.EncodeToString(k)
}

func TestBox(t *testing.T) {
	b, err := New(key())
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := b.Seal([]byte("glpat-secret"))
	if err != nil || bytes.Contains(sealed, []byte("glpat-secret")) {
		t.Fatalf("seal: %v", err)
	}
	if plain, err := b.Open(sealed); err != nil || string(plain) != "glpat-secret" {
		t.Errorf("open: %q, %v", plain, err)
	}
	again, _ := b.Seal([]byte("glpat-secret"))
	if bytes.Equal(sealed, again) {
		t.Error("each seal needs its own nonce")
	}
	other, _ := New(key())
	if _, err := other.Open(sealed); err == nil {
		t.Error("another key must not open it")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := b.Open(sealed); err == nil {
		t.Error("a changed secret must not open")
	}
	none, _ := New("")
	if _, err := none.Seal([]byte("x")); !errors.Is(err, ErrNoKey) {
		t.Errorf("without a key: %v", err)
	}
	if _, err := New("c2hvcnQ="); err == nil {
		t.Error("a short key must be refused")
	}
}
