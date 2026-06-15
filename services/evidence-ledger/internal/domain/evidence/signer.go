package evidence

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

type hmacSigner struct {
	key []byte
}

// NewHMACSigner creates a new Signer based on HMAC-SHA256.
func NewHMACSigner(key string) Signer {
	return &hmacSigner{key: []byte(key)}
}

func (s *hmacSigner) Sign(input []byte) (signature, keyID, algorithm string, err error) {
	mac := hmac.New(sha256.New, s.key)
	mac.Write(input)
	sum := mac.Sum(nil)
	sig := base64.StdEncoding.EncodeToString(sum)
	return sig, "hmac-key-v1", "HMAC_SHA256", nil
}

func (s *hmacSigner) Verify(input []byte, signature, keyID string) error {
	mac := hmac.New(sha256.New, s.key)
	mac.Write(input)
	expectedSum := mac.Sum(nil)

	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("failed to decode signature: %w", err)
	}

	if !hmac.Equal(sigBytes, expectedSum) {
		return errors.New("signature mismatch")
	}

	return nil
}
