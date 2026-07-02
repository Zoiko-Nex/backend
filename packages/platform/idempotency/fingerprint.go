package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
)

// Fingerprint returns a stable SHA-256 hex digest of the request payload bound
// to the route it was submitted against. P1-4 requires that a replayed
// Idempotency-Key with a *different* request body be rejected as a conflict
// rather than silently returning the original response. Callers store this
// fingerprint alongside the cached response and compare it on replay.
//
// method+path bind the key to a single operation so the same key reused across
// two different endpoints cannot collide into a false replay.
func Fingerprint(method, path string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}
