package evidence

import (
	"strings"
	"testing"
)

// A signature must verify against the key identified by the record's keyID, and
// an unknown keyID must fail rather than silently verifying against the current key.
func TestRSASigner_VerifyResolvesByKeyID(t *testing.T) {
	signer, err := NewRSASigner("", "", true) // ephemeral allowed for the test
	if err != nil {
		t.Fatalf("NewRSASigner: %v", err)
	}

	input := []byte("chain-input")
	sig, keyID, alg, err := signer.Sign(input)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if alg != "RSA_PSS_SHA256" || keyID == "" {
		t.Fatalf("unexpected alg=%q keyID=%q", alg, keyID)
	}

	if err := signer.Verify(input, sig, keyID); err != nil {
		t.Fatalf("Verify with correct keyID: %v", err)
	}

	// An unknown keyID must be rejected, not verified against the current key.
	if err := signer.Verify(input, sig, "rsa-deadbeefdeadbeef"); err == nil {
		t.Fatal("Verify with unknown keyID: want error, got nil")
	}
}

// Without a key path and without the ephemeral opt-in, construction must fail closed.
func TestRSASigner_FailsClosedWithoutKey(t *testing.T) {
	_, err := NewRSASigner("", "", false)
	if err == nil {
		t.Fatal("want error when no key path and ephemeral not allowed, got nil")
	}
	if !strings.Contains(err.Error(), "EVIDENCE_SIGNING_KEY_PATH is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}
