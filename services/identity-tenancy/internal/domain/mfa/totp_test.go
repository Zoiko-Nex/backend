package mfa

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

// rfcSecret is RFC 6238 Appendix B's SHA-1 seed, "12345678901234567890" in
// ASCII, base32-encoded.
var rfcSecret = base32NoPad.EncodeToString([]byte("12345678901234567890"))

// The RFC publishes 8-digit codes; a 6-digit implementation must produce their
// last six digits, since both come from the same truncated value modulo a
// power of ten. Failing this means the codes are self-consistent but do not
// match what an authenticator app computes — which no amount of round-trip
// testing against our own Code() would catch.
func TestCodeMatchesRFC6238Vectors(t *testing.T) {
	vectors := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}

	for _, v := range vectors {
		got, err := Code(rfcSecret, time.Unix(v.unix, 0).UTC())
		if err != nil {
			t.Fatalf("T=%d: unexpected error: %v", v.unix, err)
		}
		if got != v.want {
			t.Errorf("T=%d: code = %s, want %s", v.unix, got, v.want)
		}
	}
}

func TestValidateAcceptsCurrentCode(t *testing.T) {
	now := time.Unix(1111111109, 0).UTC()
	code, err := Code(rfcSecret, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !Validate(rfcSecret, code, now) {
		t.Fatal("the code generated for this instant was rejected")
	}
}

// One step of skew either side, and no more. A phone clock a few seconds out,
// or a user typing the last digit as the period rolls over, must still get in;
// a code from two minutes ago must not.
func TestValidateSkewWindow(t *testing.T) {
	now := time.Unix(1111111109, 0).UTC()

	for _, offset := range []time.Duration{-Period, 0, Period} {
		code, err := Code(rfcSecret, now.Add(offset))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !Validate(rfcSecret, code, now) {
			t.Errorf("code from offset %s should be accepted", offset)
		}
	}

	for _, offset := range []time.Duration{-4 * Period, 4 * Period} {
		code, err := Code(rfcSecret, now.Add(offset))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if Validate(rfcSecret, code, now) {
			t.Errorf("code from offset %s should be rejected", offset)
		}
	}
}

func TestValidateRejectsMalformedInput(t *testing.T) {
	now := time.Now().UTC()
	for _, code := range []string{"", "12345", "1234567", "abcdef"} {
		if Validate(rfcSecret, code, now) {
			t.Errorf("code %q should be rejected", code)
		}
	}
	if Validate("not-base32!", "123456", now) {
		t.Error("an undecodable secret must never validate")
	}
}

// Every generated secret must survive the round trip an authenticator app
// makes: decode the base32 out of the URI and compute a code from it.
func TestGenerateSecretIsUsable(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(secret, "=") {
		t.Errorf("secret %q carries base32 padding, which some apps reject", secret)
	}
	if _, err := base32NoPad.DecodeString(secret); err != nil {
		t.Fatalf("generated secret does not decode: %v", err)
	}

	now := time.Now().UTC()
	code, err := Code(secret, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !Validate(secret, code, now) {
		t.Fatal("a freshly generated secret failed to validate its own code")
	}
}

func TestGenerateSecretIsDistinctPerCall(t *testing.T) {
	seen := make(map[string]bool, 64)
	for i := 0; i < 64; i++ {
		s, err := GenerateSecret()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if seen[s] {
			t.Fatal("GenerateSecret returned a duplicate secret")
		}
		seen[s] = true
	}
}

// Users and storage round-trip secrets with spaces, lowercase and padding.
func TestNormaliseSecret(t *testing.T) {
	canonical := strings.ToUpper(rfcSecret)
	for _, in := range []string{
		strings.ToLower(canonical),
		"  " + canonical + "  ",
		insertEvery(canonical, 4, " "),
		insertEvery(canonical, 4, "-"),
		canonical + "===",
	} {
		if got := NormaliseSecret(in); got != canonical {
			t.Errorf("NormaliseSecret(%q) = %q, want %q", in, got, canonical)
		}
	}
}

// The URI must carry the issuer in BOTH the label and the query parameter —
// different authenticator builds read one or the other, and an entry that is
// missing it shows up unlabelled.
func TestProvisioningURI(t *testing.T) {
	uri := ProvisioningURI("ZoikoNex", "ops@tenant.example", rfcSecret)

	for _, want := range []string{
		"otpauth://totp/",
		// The label keeps a literal colon between issuer and account: that is
		// the canonical otpauth form, and percent-escaping it makes some apps
		// show the whole label as one opaque account name.
		"totp/ZoikoNex:ops@tenant.example?",
		"secret=" + rfcSecret,
		"issuer=ZoikoNex",
		"algorithm=SHA1",
		"digits=6",
		"period=30",
	} {
		if !strings.Contains(uri, want) {
			t.Errorf("provisioning URI %q is missing %q", uri, want)
		}
	}
}

// Guards the assumption the rest of the package rests on: the encoding used
// for secrets is unpadded standard base32, not the padded or hex variant.
func TestSecretEncodingIsUnpaddedStdBase32(t *testing.T) {
	if base32NoPad.EncodeToString([]byte("ab")) == base32.StdEncoding.EncodeToString([]byte("ab")) {
		t.Fatal("expected the unpadded encoding to differ from padded std base32")
	}
}

func insertEvery(s string, n int, sep string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%n == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	return b.String()
}
