// Package secretseal seals webhook signing secrets at rest.
//
// Why this exists at all: HMAC is symmetric. A password can be stored as a
// one-way hash because we only ever need to check a guess against it, but a
// signing secret has to be *used* — the dispatcher cannot compute an HMAC from a
// sha256 digest. So the secret must be recoverable by this service and by nothing
// else.
//
// The compromise is authenticated encryption with the key held outside the
// database: AES-256-GCM under WEBHOOK_SECRET_ENC_KEY. A stolen database dump
// yields ciphertext only. GCM (rather than raw AES) means tampering with the
// ciphertext is detected on open instead of silently producing a wrong secret and
// a stream of signature failures nobody can explain.
//
// Key rotation: sealed values carry a key-id prefix, so a future key can be
// introduced and old values opened with the previous one during re-sealing.
package secretseal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrKeyRequired    = errors.New("WEBHOOK_SECRET_ENC_KEY is required (32 bytes, hex or base64 encoded)")
	ErrKeyLength      = errors.New("WEBHOOK_SECRET_ENC_KEY must decode to exactly 32 bytes for AES-256")
	ErrMalformedSeal  = errors.New("sealed value is malformed")
	ErrUnknownKeyID   = errors.New("sealed value was produced by an unknown key id")
	ErrOpenFailed     = errors.New("sealed value failed authentication — wrong key or tampered ciphertext")
	ErrEmptyPlaintext = errors.New("refusing to seal an empty secret")
)

// sealPrefix namespaces the format so a future change is unambiguous.
const sealPrefix = "zxseal"

// Sealer seals and opens secrets.
type Sealer struct {
	keyID  string
	aead   cipher.AEAD
	oldKey map[string]cipher.AEAD
}

// New builds a Sealer from the configured key material.
//
// rawKey accepts hex or standard base64 so operators are not forced into one
// encoding by accident. keyID labels the key in sealed output; it defaults to
// "k1" for a first deployment.
func New(rawKey, keyID string) (*Sealer, error) {
	if strings.TrimSpace(rawKey) == "" {
		return nil, ErrKeyRequired
	}
	key, err := decodeKey(rawKey)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if keyID == "" {
		keyID = "k1"
	}
	return &Sealer{keyID: keyID, aead: aead, oldKey: map[string]cipher.AEAD{}}, nil
}

// AddRetiredKey registers a previous key so values sealed with it can still be
// opened while they are re-sealed under the current key.
func (s *Sealer) AddRetiredKey(keyID, rawKey string) error {
	key, err := decodeKey(rawKey)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	s.oldKey[keyID] = aead
	return nil
}

// Seal returns "zxseal.<keyID>.<base64(nonce||ciphertext)>".
func (s *Sealer) Seal(plaintext string) (string, error) {
	if plaintext == "" {
		return "", ErrEmptyPlaintext
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := s.aead.Seal(nonce, nonce, []byte(plaintext), []byte(s.keyID))
	return fmt.Sprintf("%s.%s.%s", sealPrefix, s.keyID, base64.StdEncoding.EncodeToString(sealed)), nil
}

// Open recovers a sealed secret.
func (s *Sealer) Open(sealed string) (string, error) {
	parts := strings.SplitN(sealed, ".", 3)
	if len(parts) != 3 || parts[0] != sealPrefix {
		return "", ErrMalformedSeal
	}
	keyID, encoded := parts[1], parts[2]

	aead := s.aead
	if keyID != s.keyID {
		var ok bool
		aead, ok = s.oldKey[keyID]
		if !ok {
			return "", fmt.Errorf("%w: %s", ErrUnknownKeyID, keyID)
		}
	}

	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", ErrMalformedSeal
	}
	if len(raw) < aead.NonceSize() {
		return "", ErrMalformedSeal
	}
	nonce, ciphertext := raw[:aead.NonceSize()], raw[aead.NonceSize():]

	// keyID is the additional authenticated data, so a value cannot be relabelled
	// to point at a different key without failing authentication.
	plaintext, err := aead.Open(nil, nonce, ciphertext, []byte(keyID))
	if err != nil {
		return "", ErrOpenFailed
	}
	return string(plaintext), nil
}

// KeyID identifies the current sealing key, for logs and health output.
func (s *Sealer) KeyID() string { return s.keyID }

func decodeKey(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if key, err := hex.DecodeString(raw); err == nil && len(key) == 32 {
		return key, nil
	}
	if key, err := base64.StdEncoding.DecodeString(raw); err == nil && len(key) == 32 {
		return key, nil
	}
	// Raw 32-character keys are accepted last so a plainly-typed key still works,
	// but anything of the wrong length is a hard error rather than being padded.
	if len(raw) == 32 {
		return []byte(raw), nil
	}
	return nil, ErrKeyLength
}
