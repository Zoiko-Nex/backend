// Package evidence — signing backends for the evidence chain.
//
// Two implementations are provided:
//   - HMACSigner  — symmetric HMAC-SHA256. Kept for backward-compat only. Does
//     not provide non-repudiation. Do NOT use in production.
//   - RSASigner   — asymmetric RSA-PSS-SHA256. Production-grade. Loads the
//     private key from a PEM file (path via EVIDENCE_SIGNING_KEY_PATH env var).
//     Falls back to an ephemeral key in dev/CI with a loud warning log.
//
// Both satisfy the Signer interface defined in record.go, so no domain-layer
// changes are needed when switching from HMAC to RSA.
package evidence

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
)

// ─── Legacy HMAC Signer ───────────────────────────────────────────────────────

type hmacSignerLegacy struct{ key []byte }

// NewHMACSigner creates a Signer backed by HMAC-SHA256.
// Deprecated: use NewRSASigner in all non-dev environments.
func NewHMACSigner(key string) Signer { return &hmacSignerLegacy{key: []byte(key)} }

func (s *hmacSignerLegacy) Sign(input []byte) (signature, keyID, algorithm string, err error) {
	mac := hmac.New(sha256.New, s.key)
	mac.Write(input)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), "hmac-key-v1", "HMAC_SHA256", nil
}

func (s *hmacSignerLegacy) Verify(input []byte, signature, keyID string) error {
	mac := hmac.New(sha256.New, s.key)
	mac.Write(input)
	expected := mac.Sum(nil)
	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("failed to decode signature: %w", err)
	}
	if !hmac.Equal(sigBytes, expected) {
		return errors.New("signature mismatch")
	}
	return nil
}

// ─── RSA-PSS Signer (production) ─────────────────────────────────────────────

type rsaSigner struct {
	key       *rsa.PrivateKey
	keyID     string
	algorithm string
}

// NewRSASigner loads an RSA-2048+ private key from a PEM file at keyPath and
// returns an RSA-PSS-SHA256 Signer suitable for production use.
//
// If keyPath is empty or the file does not exist, an ephemeral 2048-bit key is
// generated and a loud warning is emitted. This is ONLY acceptable in dev/CI.
//
// Key format: PKCS#8 PEM ("BEGIN PRIVATE KEY") or PKCS#1 PEM ("BEGIN RSA PRIVATE KEY").
// Generate a production key with:
//
//	openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out evidence_signing.pem
func NewRSASigner(keyPath string) (Signer, error) {
	var key *rsa.PrivateKey

	if keyPath != "" {
		data, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("evidence RSA signer: cannot read key file %q: %w", keyPath, err)
		}
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("evidence RSA signer: no PEM block found in %q", keyPath)
		}
		switch block.Type {
		case "PRIVATE KEY":
			parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("evidence RSA signer: PKCS8 parse failed: %w", err)
			}
			var ok bool
			key, ok = parsed.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.New("evidence RSA signer: key file does not contain an RSA private key")
			}
		case "RSA PRIVATE KEY":
			key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("evidence RSA signer: PKCS1 parse failed: %w", err)
			}
		default:
			return nil, fmt.Errorf("evidence RSA signer: unsupported PEM block type %q", block.Type)
		}
		slog.Info("evidence-ledger: RSA signer initialised from key file",
			slog.String("path", keyPath),
			slog.Int("bits", key.N.BitLen()),
		)
	} else {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("evidence RSA signer: ephemeral key generation failed: %w", err)
		}
		slog.Warn("evidence-ledger: using EPHEMERAL RSA signing key. " +
			"This key is discarded on restart. Set EVIDENCE_SIGNING_KEY_PATH in production.")
	}

	// Key ID = first 8 bytes of SHA-256(DER-encoded public key) as hex.
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("evidence RSA signer: marshal public key: %w", err)
	}
	thumb := sha256.Sum256(pubDER)
	keyID := fmt.Sprintf("rsa-%x", thumb[:8])

	return &rsaSigner{key: key, keyID: keyID, algorithm: "RSA_PSS_SHA256"}, nil
}

// Sign produces an RSA-PSS-SHA256 signature over the SHA-256 digest of input.
func (s *rsaSigner) Sign(input []byte) (signature, keyID, algorithm string, err error) {
	digest := sha256.Sum256(input)
	sig, err := rsa.SignPSS(rand.Reader, s.key, crypto.SHA256, digest[:], &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthEqualsHash,
	})
	if err != nil {
		return "", "", "", fmt.Errorf("RSA-PSS sign: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sig), s.keyID, s.algorithm, nil
}

// Verify verifies an RSA-PSS-SHA256 signature produced by this signer.
func (s *rsaSigner) Verify(input []byte, signature, keyID string) error {
	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("RSA-PSS verify: cannot decode signature: %w", err)
	}
	digest := sha256.Sum256(input)
	return rsa.VerifyPSS(&s.key.PublicKey, crypto.SHA256, digest[:], sigBytes, &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthEqualsHash,
	})
}
