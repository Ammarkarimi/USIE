package secretbox

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestSealOpen(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	b, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := b.Seal("token-value", "repository-credential:r1")
	if err != nil || strings.Contains(sealed, "token-value") || !strings.HasPrefix(sealed, "v1:") {
		t.Fatalf("sealed %q %v", sealed, err)
	}
	if again, _ := b.Seal("token-value", "repository-credential:r1"); again == sealed {
		t.Error("nonces must differ")
	}
	if got, err := b.Open(sealed, "repository-credential:r1"); err != nil || got != "token-value" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := b.Open(sealed, "repository-credential:r2"); err == nil {
		t.Error("a value copied to another repository must not decrypt")
	}
	other, _ := New(base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")))
	if _, err := other.Open(sealed, "repository-credential:r1"); err == nil {
		t.Error("another key must not decrypt")
	}
	if _, err := New("short"); err == nil {
		t.Error("short key accepted")
	}
	if _, err := New(""); err != ErrNoKey {
		t.Error("empty key")
	}
	if string(b.MAC("a", "m")) == string(b.MAC("b", "m")) {
		t.Error("MACs for different purposes must differ")
	}
}
