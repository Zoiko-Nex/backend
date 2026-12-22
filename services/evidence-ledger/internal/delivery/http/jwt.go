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
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	ErrTokenExpired  = errors.New("token is expired")
	ErrTokenNotYet   = errors.New("token is not valid yet")
	ErrTokenInvalid  = errors.New("token is invalid")
	ErrInvalidIssuer = errors.New("token issuer is not the expected issuer")
	ErrInvalidAud    = errors.New("token audience is not the expected audience")
	ErrInvalidAlg   = errors.New("unsupported token algorithm (only RS256 allowed)")
	ErrNoKey        = errors.New("no key found for kid")
	ErrJWKSRequired = errors.New("IDENTITY_JWKS_URL is required (set ALLOW_DEV_JWT=true for local dev only)")
)

// JWTClaims are the standard ZoikoNex JWT claims.
type JWTClaims struct {
	Sub      string   `json:"sub"`
	Exp      int64    `json:"exp"`
	Iat      int64    `json:"iat"`
	Nbf      int64    `json:"nbf"`
	Iss      string   `json:"iss"`
	Aud      string   `json:"aud"`
	TenantID string   `json:"tenant_id"`
	BrandID  string   `json:"brand_id"`
	Email    string   `json:"email"`
	Roles    []string `json:"roles"`
}

// JWTVerifier verifies RS256 JWTs. In dev mode (no JWKS URL) it generates its own RSA key.
type JWTVerifier struct {
	mu         sync.RWMutex
	privateKey *rsa.PrivateKey
	publicKey  *rsa.PublicKey
	kid        string
	jwksURL    string
	cachedKeys map[string]*rsa.PublicKey
	cacheAt    time.Time
	// Optional claim validation (empty = skip). From JWT_EXPECTED_ISSUER/AUDIENCE.
	expectedIss string
	expectedAud string
}

const jwksCacheTTL = 5 * time.Minute
const devKID = "zoikonex-evidence-dev-key"

// NewJWTVerifier creates a verifier. If jwksURL is empty it runs in dev mode
// with an auto-generated RSA key (SignToken is then available for smoke tests).
func NewJWTVerifier(jwksURL string) (*JWTVerifier, error) {
	v := &JWTVerifier{
		jwksURL:     jwksURL,
		cachedKeys:  make(map[string]*rsa.PublicKey),
		expectedIss: os.Getenv("JWT_EXPECTED_ISSUER"),
		expectedAud: os.Getenv("JWT_EXPECTED_AUDIENCE"),
	}
	if jwksURL == "" {
		// Fail CLOSED: without a JWKS endpoint the verifier would self-mint and
		// self-trust tokens (auth bypass). Require explicit opt-in for local dev.
		if os.Getenv("ALLOW_DEV_JWT") != "true" {
			return nil, ErrJWKSRequired
		}
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("generate dev RSA key: %w", err)
		}
		v.privateKey = priv
		v.publicKey = &priv.PublicKey
		v.kid = devKID
	}
	return v, nil
}

// VerifyToken parses and validates a raw JWT string.
func (v *JWTVerifier) VerifyToken(tokenStr string) (*JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, ErrTokenInvalid
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	var header struct {
		Kid string `json:"kid"`
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, ErrTokenInvalid
	}
	if header.Alg != "RS256" {
		return nil, ErrInvalidAlg
	}

	// The signature is checked before any claim is read, so an unsigned or
	// forged token is never parsed for trust decisions.
	pub, err := v.resolveKey(header.Kid)
	if err != nil {
		return nil, err
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	hashed := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, hashed[:], sigBytes); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenInvalid, err)
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	var claims JWTClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, ErrTokenInvalid
	}
	now := time.Now().Unix()
	if now > claims.Exp {
		return nil, ErrTokenExpired
	}
	if claims.Nbf != 0 && now < claims.Nbf {
		return nil, ErrTokenNotYet
	}
	if v.expectedIss != "" && claims.Iss != v.expectedIss {
		return nil, ErrInvalidIssuer
	}
	if v.expectedAud != "" && claims.Aud != v.expectedAud {
		return nil, ErrInvalidAud
	}
	return &claims, nil
}

func (v *JWTVerifier) resolveKey(kid string) (*rsa.PublicKey, error) {
	// Dev mode — use local key
	if v.jwksURL == "" {
		v.mu.RLock()
		pub := v.publicKey
		v.mu.RUnlock()
		return pub, nil
	}

	// JWKS federation — fetch and cache
	v.mu.Lock()
	defer v.mu.Unlock()
	if time.Since(v.cacheAt) < jwksCacheTTL {
		if k, ok := v.cachedKeys[kid]; ok {
			return k, nil
		}
	}
	if err := v.fetchJWKS(); err != nil {
		return nil, err
	}
	k, ok := v.cachedKeys[kid]
	if !ok {
		return nil, ErrNoKey
	}
	return k, nil
}

func (v *JWTVerifier) fetchJWKS() error {
	resp, err := http.Get(v.jwksURL) //nolint:gosec
	if err != nil {
		return fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()

	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return fmt.Errorf("decode JWKS: %w", err)
	}

	newKeys := make(map[string]*rsa.PublicKey)
	for _, k := range set.Keys {
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		newKeys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e}
	}
	v.cachedKeys = newKeys
	v.cacheAt = time.Now()
	return nil
}

// SignToken signs a claims set — dev mode only (no JWKS URL configured).
func (v *JWTVerifier) SignToken(claims JWTClaims) (string, error) {
	v.mu.RLock()
	priv := v.privateKey
	kid := v.kid
	v.mu.RUnlock()
	if priv == nil {
		return "", errors.New("SignToken unavailable: verifier is in JWKS federation mode")
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	h64 := base64.RawURLEncoding.EncodeToString(header)
	claimsB, _ := json.Marshal(claims)
	c64 := base64.RawURLEncoding.EncodeToString(claimsB)
	sigInput := h64 + "." + c64
	hashed := sha256.Sum256([]byte(sigInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, hashed[:])
	if err != nil {
		return "", err
	}
	return sigInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// PublicKeyPEM returns the dev public key in PEM format (for JWKS endpoint or debug).
func (v *JWTVerifier) PublicKeyPEM() string {
	v.mu.RLock()
	pub := v.publicKey
	v.mu.RUnlock()
	if pub == nil {
		return ""
	}
	b, _ := x509.MarshalPKIXPublicKey(pub)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: b}))
}
