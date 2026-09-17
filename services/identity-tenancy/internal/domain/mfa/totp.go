// Package mfa implements time-based one-time passwords (RFC 6238) — the
// scheme Google Authenticator, 1Password, Authy and every other authenticator
// app speak.
//
// It is written against the standard library rather than pulled in as a
// dependency: the whole algorithm is HMAC over a counter plus a modulo, the
// service already links crypto/hmac, and a vendored implementation is one
// fewer supply-chain surface on the authentication path.
//
// Parameters are fixed at the values authenticator apps assume when the
// otpauth:// URI omits them — SHA-1, 6 digits, 30-second period. They are not
// configurable on purpose: a tenant who sets 8 digits or SHA-512 produces a
// QR code that silently fails to validate in most apps, and the failure looks
// exactly like a wrong code.
package mfa

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// Digits is the length of a generated code.
	Digits = 6
	// Period is the length of one time step.
	Period = 30 * time.Second
	// secretBytes is the size of a generated shared secret. RFC 4226 §4 sets
	// 128 bits as the floor and recommends 160 — which is also the SHA-1
	// block-adjacent size every authenticator app handles without complaint,
	// and encodes to exactly 32 base32 characters with no padding.
	secretBytes = 20
	// skewSteps is how many time steps either side of "now" are accepted.
	// One step means a code stays valid for at most 90 seconds. This is not
	// generosity: a phone clock drifting by a few seconds, or a user typing
	// the last digit as the period rolls over, is the single most common
	// cause of a correct code being rejected.
	skewSteps = 1
)

// base32NoPad is the encoding authenticator apps expect in an otpauth:// URI:
// standard base32 alphabet, uppercase, no "=" padding. Padding in the secret
// parameter is rejected outright by some apps and silently mis-decoded by
// others.
var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateSecret returns a new base32-encoded shared secret.
func GenerateSecret() (string, error) {
	buf := make([]byte, secretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate MFA secret: %w", err)
	}
	return base32NoPad.EncodeToString(buf), nil
}

// NormaliseSecret makes a user- or storage-supplied secret decodable: apps and
// humans reproduce secrets with spaces, lowercase letters and stray padding.
func NormaliseSecret(secret string) string {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	return strings.TrimRight(s, "=")
}

// Code returns the TOTP code for secret at time t.
func Code(secret string, t time.Time) (string, error) {
	key, err := base32NoPad.DecodeString(NormaliseSecret(secret))
	if err != nil {
		return "", fmt.Errorf("MFA secret is not valid base32: %w", err)
	}
	if len(key) == 0 {
		return "", fmt.Errorf("MFA secret is empty")
	}
	return hotp(key, uint64(t.UTC().Unix())/uint64(Period.Seconds())), nil
}

// hotp is RFC 4226 §5.3: HMAC-SHA1 the counter, take the dynamically-offset
// 4-byte window, mask the sign bit, and reduce modulo 10^Digits.
func hotp(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)

	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff

	mod := uint32(1)
	for i := 0; i < Digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", Digits, value%mod)
}

// Validate reports whether code is correct for secret at time t, accepting one
// time step of clock skew either side.
//
// The comparison is constant-time. A byte-by-byte early return leaks how much
// of a guessed code was right, which over enough attempts narrows a six-digit
// space far faster than brute force — and unlike a password, the code space is
// small enough for that to matter.
func Validate(secret, code string, t time.Time) bool {
	code = strings.TrimSpace(code)
	if len(code) != Digits {
		return false
	}
	for step := -skewSteps; step <= skewSteps; step++ {
		want, err := Code(secret, t.Add(time.Duration(step)*Period))
		if err != nil {
			return false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return true
		}
	}
	return false
}

// ProvisioningURI builds the otpauth:// URI encoded into the enrolment QR code.
//
// The label is "Issuer:account" and the issuer is ALSO repeated as a query
// parameter. That duplication looks redundant and is not: older Google
// Authenticator builds read the issuer only from the label, newer ones only
// from the parameter, and omitting either makes the entry show up unlabelled
// in one of them — which, for a user holding codes for a dozen services, is
// indistinguishable from the wrong account.
func ProvisioningURI(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)

	q := url.Values{}
	q.Set("secret", NormaliseSecret(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprintf("%d", Digits))
	q.Set("period", fmt.Sprintf("%d", int(Period.Seconds())))

	return "otpauth://totp/" + label + "?" + q.Encode()
}
