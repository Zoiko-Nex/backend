package secretseal

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const testKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestSealOpen_RoundTrip(t *testing.T) {
	s, err := New(testKeyHex, "k1")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	secret := "whsec_abc123"
	sealed, err := s.Seal(secret)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if strings.Contains(sealed, secret) {
		t.Fatal("the plaintext secret is visible in the sealed value")
	}
	if !strings.HasPrefix(sealed, "zxseal.k1.") {
		t.Fatalf("unexpected sealed format: %s", sealed)
	}

	got, err := s.Open(sealed)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got != secret {
		t.Fatalf("round trip returned %q, want %q", got, secret)
	}
}

// GCM uses a fresh nonce per seal, so the same secret must not produce the same
// ciphertext twice — otherwise identical secrets are identifiable in a dump.
func TestSeal_IsNonDeterministic(t *testing.T) {
	s, _ := New(testKeyHex, "k1")
	a, _ := s.Seal("same-secret")
	b, _ := s.Seal("same-secret")
	if a == b {
		t.Fatal("sealing the same secret twice produced identical ciphertext")
	}
}

func TestOpen_DetectsTampering(t *testing.T) {
	s, _ := New(testKeyHex, "k1")
	sealed, _ := s.Seal("whsec_abc")

	// Flip a byte in the base64 payload.
	parts := strings.SplitN(sealed, ".", 3)
	raw, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	raw[len(raw)-1] ^= 0xFF
	tampered := parts[0] + "." + parts[1] + "." + base64.StdEncoding.EncodeToString(raw)

	if _, err := s.Open(tampered); !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("expected ErrOpenFailed on tampered ciphertext, got %v", err)
	}
}

func TestOpen_RejectsWrongKey(t *testing.T) {
	s1, _ := New(testKeyHex, "k1")
	other := strings.Repeat("ff", 32)
	s2, _ := New(other, "k1")

	sealed, _ := s1.Seal("whsec_abc")
	if _, err := s2.Open(sealed); !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("expected ErrOpenFailed with a different key, got %v", err)
	}
}

// The key id is authenticated data, so relabelling a value to point at another
// key must fail rather than silently decrypt.
func TestOpen_RejectsRelabelledKeyID(t *testing.T) {
	s, _ := New(testKeyHex, "k1")
	if err := s.AddRetiredKey("k0", strings.Repeat("ab", 32)); err != nil {
		t.Fatalf("AddRetiredKey: %v", err)
	}

	sealed, _ := s.Seal("whsec_abc")
	relabelled := strings.Replace(sealed, "zxseal.k1.", "zxseal.k0.", 1)
	if _, err := s.Open(relabelled); err == nil {
		t.Fatal("expected a relabelled key id to be rejected")
	}
}

func TestOpen_RetiredKeyStillWorks(t *testing.T) {
	oldKeyHex := strings.Repeat("ab", 32)

	oldSealer, _ := New(oldKeyHex, "k0")
	sealedUnderOld, _ := oldSealer.Seal("whsec_legacy")

	newSealer, _ := New(testKeyHex, "k1")
	if _, err := newSealer.Open(sealedUnderOld); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("expected ErrUnknownKeyID before registering the retired key, got %v", err)
	}
	if err := newSealer.AddRetiredKey("k0", oldKeyHex); err != nil {
		t.Fatalf("AddRetiredKey: %v", err)
	}
	got, err := newSealer.Open(sealedUnderOld)
	if err != nil {
		t.Fatalf("Open with retired key: %v", err)
	}
	if got != "whsec_legacy" {
		t.Fatalf("got %q", got)
	}
}

func TestNew_KeyValidation(t *testing.T) {
	if _, err := New("", "k1"); !errors.Is(err, ErrKeyRequired) {
		t.Errorf("empty key: expected ErrKeyRequired, got %v", err)
	}
	// A short key must be a hard error, never silently padded.
	if _, err := New("tooshort", "k1"); !errors.Is(err, ErrKeyLength) {
		t.Errorf("short key: expected ErrKeyLength, got %v", err)
	}

	// Hex, base64 and a raw 32-char key are all accepted.
	if _, err := New(testKeyHex, "k1"); err != nil {
		t.Errorf("hex key rejected: %v", err)
	}
	keyBytes, _ := hex.DecodeString(testKeyHex)
	if _, err := New(base64.StdEncoding.EncodeToString(keyBytes), "k1"); err != nil {
		t.Errorf("base64 key rejected: %v", err)
	}
	if _, err := New(strings.Repeat("x", 32), "k1"); err != nil {
		t.Errorf("raw 32-char key rejected: %v", err)
	}
}

func TestSeal_RefusesEmptySecret(t *testing.T) {
	s, _ := New(testKeyHex, "k1")
	if _, err := s.Seal(""); !errors.Is(err, ErrEmptyPlaintext) {
		t.Fatalf("expected ErrEmptyPlaintext, got %v", err)
	}
}

func TestOpen_RejectsMalformedInput(t *testing.T) {
	s, _ := New(testKeyHex, "k1")
	for _, bad := range []string{"", "nonsense", "zxseal.k1", "wrongprefix.k1.abc", "zxseal.k1.not-base64!!"} {
		if _, err := s.Open(bad); err == nil {
			t.Errorf("expected %q to be rejected", bad)
		}
	}
}
