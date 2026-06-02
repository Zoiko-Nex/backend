package http

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

var (
	ErrTokenExpired = errors.New("token is expired")
	ErrInvalidSig   = errors.New("invalid signature")
	ErrMalformed    = errors.New("malformed token")
)

// JWTClaims holds standard OAuth2/OIDC claims matching the contract.
type JWTClaims struct {
	Iss          string   `json:"iss"`
	Sub          string   `json:"sub"`
	Aud          string   `json:"aud"`
	Exp          int64    `json:"exp"`
	Nbf          int64    `json:"nbf"`
	Iat          int64    `json:"iat"`
	Jti          string   `json:"jti"`
	TenantID     string   `json:"tenant_id"`
	BrandID      string   `json:"brand_id"`
	IdentityType string   `json:"identity_type"` // "Human" or "Machine"
	Email        string   `json:"email"`
	Groups       []string `json:"groups"`
	Roles        []string `json:"roles"`
}

// JWKSKey defines a single JSON Web Key for OIDC discovery.
type JWKSKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// JWKS defines the wrapper for key list.
type JWKS struct {
	Keys []JWKSKey `json:"keys"`
}

type JWTManager struct {
	mu         sync.RWMutex
	privateKey *rsa.PrivateKey
	kid        string
}

func NewJWTManager() (*JWTManager, error) {
	// Generate an RS256 signing key pair dynamically at startup
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("failed to generate RSA key: %w", err)
	}

	return &JWTManager{
		privateKey: priv,
		kid:        "zoikonex-default-key-id",
	}, nil
}

// SignToken signs claims and returns standard RS256 token string.
func (m *JWTManager) SignToken(claims JWTClaims) (string, error) {
	m.mu.RLock()
	priv := m.privateKey
	kid := m.kid
	m.mu.RUnlock()

	header := map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": kid,
	}

	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)

	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsJSON)

	signingInput := headerB64 + "." + claimsB64
	hashed := sha256.Sum256([]byte(signingInput))

	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, hashed[:])
	if err != nil {
		return "", fmt.Errorf("failed to sign JWT: %w", err)
	}
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)

	return signingInput + "." + sigB64, nil
}

// VerifyToken decodes and validates an RS256 signed JWT token.
func (m *JWTManager) VerifyToken(tokenStr string) (*JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, ErrMalformed
	}

	signingInput := parts[0] + "." + parts[1]
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrMalformed
	}

	m.mu.RLock()
	pub := &m.privateKey.PublicKey
	m.mu.RUnlock()

	hashed := sha256.Sum256([]byte(signingInput))
	err = rsa.VerifyPKCS1v15(pub, crypto.SHA256, hashed[:], sig)
	if err != nil {
		return nil, ErrInvalidSig
	}

	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrMalformed
	}

	var claims JWTClaims
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		return nil, ErrMalformed
	}

	// Validate expiration time
	if time.Now().Unix() > claims.Exp {
		return nil, ErrTokenExpired
	}

	return &claims, nil
}

// GetJWKS marshals the public RSA key components to JWKS format.
func (m *JWTManager) GetJWKS() JWKS {
	m.mu.RLock()
	pub := &m.privateKey.PublicKey
	kid := m.kid
	m.mu.RUnlock()

	// Encode modulus n and exponent e in raw URL safe base64
	n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	e := base64.RawURLEncoding.EncodeToString(eBytes)

	return JWKS{
		Keys: []JWKSKey{
			{
				Kty: "RSA",
				Use: "sig",
				Alg: "RS256",
				Kid: kid,
				N:   n,
				E:   e,
			},
		},
	}
}
