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
	"path/filepath"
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
	// trusted maps keyID -> public key. It always contains the current signing
	// key and any rotated-out predecessors, so Verify can validate a record
	// against the exact key that signed it (P0-6: key rotation must preserve
	// historical verification).
	trusted map[string]*rsa.PublicKey
}

// NewRSASigner loads an RSA-2048+ private key from a PEM file at keyPath and
// returns an RSA-PSS-SHA256 Signer suitable for production use.
//
// trustedKeysDir, when non-empty, is scanned for additional PEM public keys
// (rotated-out signing keys). Each is registered under its keyID so historical
// records signed by a previous key still verify after rotation.
//
// If keyPath is empty the signer fails unless allowEphemeral is true (dev/CI
// only), in which case a throwaway key is generated with a loud warning. In
// production allowEphemeral must be false so a missing key fails closed rather
// than silently signing with a key that vanishes on restart.
//
// Key format: PKCS#8 PEM ("BEGIN PRIVATE KEY") or PKCS#1 PEM ("BEGIN RSA PRIVATE KEY").
// Generate a production key with:
//
//	openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out evidence_signing.pem
func NewRSASigner(keyPath, trustedKeysDir string, allowEphemeral bool) (Signer, error) {
	var key *rsa.PrivateKey

	switch {
	case keyPath != "":
		var err error
		key, err = loadRSAPrivateKey(keyPath)
		if err != nil {
			return nil, err
		}
		slog.Info("evidence-ledger: RSA signer initialised from key file",
			slog.String("path", keyPath),
			slog.Int("bits", key.N.BitLen()),
		)
	case allowEphemeral:
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("evidence RSA signer: ephemeral key generation failed: %w", err)
		}
		slog.Warn("evidence-ledger: using EPHEMERAL RSA signing key (EVIDENCE_ALLOW_EPHEMERAL_KEY=true). " +
			"This key is discarded on restart and CANNOT verify historical records. Dev/CI only.")
	default:
		return nil, errors.New("evidence RSA signer: EVIDENCE_SIGNING_KEY_PATH is required " +
			"(no ephemeral fallback in production; set EVIDENCE_ALLOW_EPHEMERAL_KEY=true only for dev/CI)")
	}

	keyID, err := publicKeyID(&key.PublicKey)
	if err != nil {
		return nil, err
	}

	trusted := map[string]*rsa.PublicKey{keyID: &key.PublicKey}

	// Register any rotated-out public keys so their records still verify.
	if trustedKeysDir != "" {
		if err := loadTrustedPublicKeys(trustedKeysDir, trusted); err != nil {
			return nil, err
		}
	}

	return &rsaSigner{key: key, keyID: keyID, algorithm: "RSA_PSS_SHA256", trusted: trusted}, nil
}

// loadRSAPrivateKey reads a PKCS#8 or PKCS#1 RSA private key from a PEM file.
func loadRSAPrivateKey(keyPath string) (*rsa.PrivateKey, error) {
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
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("evidence RSA signer: key file does not contain an RSA private key")
		}
		return key, nil
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("evidence RSA signer: PKCS1 parse failed: %w", err)
		}
		return key, nil
	default:
		return nil, fmt.Errorf("evidence RSA signer: unsupported PEM block type %q", block.Type)
	}
}

// loadTrustedPublicKeys registers every *.pem public key in dir under its keyID.
func loadTrustedPublicKeys(dir string, into map[string]*rsa.PublicKey) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("evidence RSA signer: cannot read trusted keys dir %q: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return fmt.Errorf("evidence RSA signer: cannot read trusted key %q: %w", e.Name(), err)
		}
		block, _ := pem.Decode(data)
		if block == nil {
			continue // skip non-PEM files
		}
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return fmt.Errorf("evidence RSA signer: parse trusted key %q: %w", e.Name(), err)
		}
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			continue // ignore non-RSA keys
		}
		id, err := publicKeyID(rsaPub)
		if err != nil {
			return err
		}
		into[id] = rsaPub
		slog.Info("evidence-ledger: registered trusted (rotated-out) verification key", slog.String("key_id", id))
	}
	return nil
}

// publicKeyID = "rsa-" + first 8 bytes of SHA-256(DER public key) as hex.
func publicKeyID(pub *rsa.PublicKey) (string, error) {
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("evidence RSA signer: marshal public key: %w", err)
	}
	thumb := sha256.Sum256(pubDER)
	return fmt.Sprintf("rsa-%x", thumb[:8]), nil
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

// Verify verifies an RSA-PSS-SHA256 signature against the public key identified
// by keyID — the keyID stored on the record, NOT necessarily the current signing
// key. This is what lets historical records keep verifying across key rotation
// (P0-6). An unknown keyID is a hard failure: we will not fall back to the
// current key, because doing so would mask a tampered or unverifiable record.
func (s *rsaSigner) Verify(input []byte, signature, keyID string) error {
	pub, ok := s.trusted[keyID]
	if !ok {
		return fmt.Errorf("RSA-PSS verify: no trusted key for key_id %q (rotated-out key not registered?)", keyID)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("RSA-PSS verify: cannot decode signature: %w", err)
	}
	digest := sha256.Sum256(input)
	return rsa.VerifyPSS(pub, crypto.SHA256, digest[:], sigBytes, &rsa.PSSOptions{
		SaltLength: rsa.PSSSaltLengthEqualsHash,
	})
}
