package http

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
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
	// PlatformTenant is true only when the subject belongs to the platform
	// tenant. Consumers require it in addition to a platform role name.
	PlatformTenant bool `json:"platform_tenant,omitempty"`
	// StepUpSub is who confirmed an action. Only a step-up token has it, and such
	// a token has no Sub, so it is not a session (packages/platform/stepup).
	StepUpSub string `json:"step_up_sub,omitempty"`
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

// NewJWTManager builds the RS256 signing manager.
//
// In production the signing key MUST be stable across restarts and across
// replicas — otherwise every restart mints a new key under the same `kid`,
// and downstream services that cached the JWKS by `kid` reject all freshly
// minted tokens with "invalid signature" until they too restart (the JWKS
// staleness failure mode). To guarantee stability the key is loaded from, in
// order of precedence:
//   - JWT_SIGNING_KEY_FILE — path to a mounted PEM file (preferred: lets the
//     key be delivered as a Docker/K8s secret, never committed or env-inlined);
//   - JWT_SIGNING_KEY_PEM  — the PEM content inline in an env var.
// Both accept PKCS#1 ("RSA PRIVATE KEY") or PKCS#8 ("PRIVATE KEY") blocks.
//
// If neither is set we fall back to generating an ephemeral key — fine for a
// single-instance local/dev run, NOT for production. The key id is derived
// deterministically from the public key so a given key always publishes under
// the same `kid`.
func NewJWTManager() (*JWTManager, error) {
	if path := strings.TrimSpace(os.Getenv("JWT_SIGNING_KEY_FILE")); path != "" {
		pemBytes, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("failed to read JWT_SIGNING_KEY_FILE %q: %w", path, err)
		}
		priv, err := parseRSAPrivateKeyPEM(string(pemBytes))
		if err != nil {
			return nil, fmt.Errorf("failed to parse JWT_SIGNING_KEY_FILE %q: %w", path, err)
		}
		slog.Info("JWT signing key loaded from JWT_SIGNING_KEY_FILE (stable across restarts)", slog.String("path", path))
		return &JWTManager{privateKey: priv, kid: kidForKey(&priv.PublicKey)}, nil
	}
	if pemStr := os.Getenv("JWT_SIGNING_KEY_PEM"); strings.TrimSpace(pemStr) != "" {
		priv, err := parseRSAPrivateKeyPEM(pemStr)
		if err != nil {
			return nil, fmt.Errorf("failed to load JWT_SIGNING_KEY_PEM: %w", err)
		}
		slog.Info("JWT signing key loaded from JWT_SIGNING_KEY_PEM (stable across restarts)")
		return &JWTManager{privateKey: priv, kid: kidForKey(&priv.PublicKey)}, nil
	}

	// Dev/local fallback — ephemeral key, regenerated each start.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("failed to generate RSA key: %w", err)
	}
	slog.Warn("JWT_SIGNING_KEY_PEM not set — using an EPHEMERAL signing key. " +
		"Tokens break across restarts/replicas; set JWT_SIGNING_KEY_PEM in any shared/prod environment.")
	return &JWTManager{privateKey: priv, kid: "zoikonex-default-key-id"}, nil
}

// parseRSAPrivateKeyPEM accepts PKCS#1 ("RSA PRIVATE KEY") or PKCS#8
// ("PRIVATE KEY") PEM blocks.
func parseRSAPrivateKeyPEM(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("not a valid PKCS#1 or PKCS#8 RSA key: %w", err)
	}
	rsaKey, ok := keyAny.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("PEM key is not RSA")
	}
	return rsaKey, nil
}

// kidForKey derives a stable, deterministic key id from the public key, so the
// same signing key always publishes under the same `kid` in the JWKS.
func kidForKey(pub *rsa.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "zoikonex-default-key-id"
	}
	sum := sha256.Sum256(der)
	return "zoikonex-" + base64.RawURLEncoding.EncodeToString(sum[:8])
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
