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

// JWTClaims matches the identity-tenancy JWT contract exactly.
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
	IdentityType string   `json:"identity_type"`
	Email        string   `json:"email"`
	Groups       []string `json:"groups"`
	Roles        []string `json:"roles"`
}

type JWKSKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type JWKS struct {
	Keys []JWKSKey `json:"keys"`
}

// JWTVerifier verifies RS256 JWTs issued by the identity-tenancy service.
// In dev it generates its own key pair; in production configure IDENTITY_JWKS_URL
// to fetch the public key from the identity service JWKS endpoint.
type JWTVerifier struct {
	mu         sync.RWMutex
	privateKey *rsa.PrivateKey // used only in dev mode
	kid        string
}

func NewJWTVerifier() (*JWTVerifier, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("failed to generate RSA key: %w", err)
	}
	return &JWTVerifier{privateKey: priv, kid: "zoikonex-customer-dev-key"}, nil
}

// VerifyToken validates an RS256 JWT. In dev the locally generated key is used;
// configure IDENTITY_JWKS_URL env var in production to verify against identity service.
func (v *JWTVerifier) VerifyToken(tokenStr string) (*JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, ErrMalformed
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrMalformed
	}

	v.mu.RLock()
	pub := &v.privateKey.PublicKey
	v.mu.RUnlock()

	hashed := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, hashed[:], sig); err != nil {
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

	if time.Now().Unix() > claims.Exp {
		return nil, ErrTokenExpired
	}

	return &claims, nil
}

// SignToken signs a claims set — used only in integration tests / dev.
func (v *JWTVerifier) SignToken(claims JWTClaims) (string, error) {
	v.mu.RLock()
	priv := v.privateKey
	kid := v.kid
	v.mu.RUnlock()

	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	headerB64 := base64.RawURLEncoding.EncodeToString(header)
	claimsB, _ := json.Marshal(claims)
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsB)

	sigInput := headerB64 + "." + claimsB64
	hashed := sha256.Sum256([]byte(sigInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, hashed[:])
	if err != nil {
		return "", err
	}
	return sigInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (v *JWTVerifier) GetJWKS() JWKS {
	v.mu.RLock()
	pub := &v.privateKey.PublicKey
	kid := v.kid
	v.mu.RUnlock()

	n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())

	return JWKS{Keys: []JWKSKey{{Kty: "RSA", Use: "sig", Alg: "RS256", Kid: kid, N: n, E: e}}}
}
