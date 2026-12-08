package grpc

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// randomString returns n bytes from crypto/rand, base64url-encoded without
// padding. Every credential this service hands out is generated here; none is
// derived from the clock or a constant.
func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random credential: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// newAPIKey returns a plaintext API key, its lookup prefix and the hash that is
// stored. The plaintext is returned to the caller once and never stored.
//
// The prefix fits identity.api_keys.token_prefix (VARCHAR(8)) and the hash is
// SHA-256 hex, as the column (VARCHAR(64), "SHA-256 Hash") expects. A fast
// hash is appropriate here, unlike for passwords: the key is 32 random bytes,
// so it cannot be guessed from its hash.
func newAPIKey() (plaintext, prefix, hash string, err error) {
	id, err := randomString(4) // 6 characters
	if err != nil {
		return "", "", "", err
	}
	secret, err := randomString(32)
	if err != nil {
		return "", "", "", err
	}
	prefix = "zk" + id
	plaintext = prefix + "." + secret
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, prefix, hex.EncodeToString(sum[:]), nil
}

// newClientSecret returns an OAuth client secret and its bcrypt hash. bcrypt
// because the token endpoint verifies client secrets with
// bcrypt.CompareHashAndPassword (delivery/http/handlers.go, client_credentials).
func newClientSecret() (plaintext, hash string, err error) {
	plaintext, err = randomString(32)
	if err != nil {
		return "", "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(plaintext), bcrypt.DefaultCost)
	if err != nil {
		return "", "", fmt.Errorf("hash client secret: %w", err)
	}
	return plaintext, string(h), nil
}

// minPasswordLength matches the HTTP API's password rule.
const minPasswordLength = 12
