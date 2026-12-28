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
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	ErrTokenExpired  = errors.New("token is expired")
	ErrTokenNotYet   = errors.New("token is not yet valid (nbf)")
	ErrInvalidSig    = errors.New("invalid signature")
	ErrInvalidAlg    = errors.New("unsupported token algorithm (only RS256 allowed)")
	ErrInvalidIssuer = errors.New("invalid token issuer")
	ErrInvalidAud    = errors.New("invalid token audience")
	ErrMalformed     = errors.New("malformed token")
	ErrUnknownKey    = errors.New("token signed by an unknown key (kid not in JWKS)")
	ErrJWKSRequired  = errors.New("IDENTITY_JWKS_URL is required (set ALLOW_DEV_JWT=true for local dev only)")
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
	// PlatformTenant is identity-tenancy's own statement that the token belongs
	// to the platform tenant.
	PlatformTenant bool `json:"platform_tenant"`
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

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

// JWTVerifier verifies RS256 JWTs issued by identity-tenancy. Production: set
// IDENTITY_JWKS_URL to the identity-tenancy JWKS endpoint (verify by kid).
// Without it the constructor fails closed unless ALLOW_DEV_JWT=true is set, in
// which case a self-generated local key is used (local dev only — this trusts
// self-minted tokens and must never be enabled in production).
type JWTVerifier struct {
	mu sync.RWMutex

	privateKey *rsa.PrivateKey
	kid        string

	jwksURL    string
	httpClient *http.Client
	cache      map[string]*rsa.PublicKey
	cacheAt    time.Time
	cacheTTL   time.Duration

	// Optional claim validation (empty = skip that check). Sourced from
	// JWT_EXPECTED_ISSUER / JWT_EXPECTED_AUDIENCE.
	expectedIss string
	expectedAud string
}

func NewJWTVerifier(jwksURL string) (*JWTVerifier, error) {
	v := &JWTVerifier{
		kid:         "zoikonex-payments-dev-key",
		jwksURL:     strings.TrimSpace(jwksURL),
		httpClient:  &http.Client{Timeout: 5 * time.Second},
		cache:       make(map[string]*rsa.PublicKey),
		cacheTTL:    5 * time.Minute,
		expectedIss: os.Getenv("JWT_EXPECTED_ISSUER"),
		expectedAud: os.Getenv("JWT_EXPECTED_AUDIENCE"),
	}
	if v.jwksURL == "" {
		// Fail CLOSED: without a JWKS endpoint the verifier would self-mint and
		// self-trust tokens, an auth bypass. Only allow the dev fallback when an
		// operator has explicitly opted in for local development.
		if os.Getenv("ALLOW_DEV_JWT") != "true" {
			return nil, ErrJWKSRequired
		}
		priv, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("failed to generate RSA key: %w", err)
		}
		v.privateKey = priv
	}
	return v, nil
}

func (v *JWTVerifier) VerifyToken(tokenStr string) (*JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, ErrMalformed
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrMalformed
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerJSON, &hdr); err != nil {
		return nil, ErrMalformed
	}
	// Algorithm allow-list: reject "none"/HS* confusion explicitly rather than
	// relying on the downstream RSA verify to fail.
	if hdr.Alg != "RS256" {
		return nil, ErrInvalidAlg
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrMalformed
	}
	pub, err := v.publicKeyFor(hdr.Kid)
	if err != nil {
		return nil, err
	}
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

func (v *JWTVerifier) publicKeyFor(kid string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	if v.jwksURL == "" {
		pub := &v.privateKey.PublicKey
		v.mu.RUnlock()
		return pub, nil
	}
	if key, ok := v.cache[kid]; ok && time.Since(v.cacheAt) < v.cacheTTL {
		v.mu.RUnlock()
		return key, nil
	}
	v.mu.RUnlock()

	if err := v.refreshJWKS(); err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if key, ok := v.cache[kid]; ok {
		return key, nil
	}
	if kid == "" && len(v.cache) == 1 {
		for _, key := range v.cache {
			return key, nil
		}
	}
	return nil, ErrUnknownKey
}

func (v *JWTVerifier) refreshJWKS() error {
	resp, err := v.httpClient.Get(v.jwksURL)
	if err != nil {
		return fmt.Errorf("fetch JWKS from %s: %w", v.jwksURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("JWKS endpoint %s returned status %d", v.jwksURL, resp.StatusCode)
	}
	var jwks JWKS
	if err := json.NewDecoder(resp.Body).Decode(&jwks); err != nil {
		return fmt.Errorf("decode JWKS: %w", err)
	}
	parsed := make(map[string]*rsa.PublicKey, len(jwks.Keys))
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" {
			continue
		}
		pub, err := jwkToPublicKey(k)
		if err != nil {
			return fmt.Errorf("parse JWK kid=%s: %w", k.Kid, err)
		}
		parsed[k.Kid] = pub
	}
	if len(parsed) == 0 {
		return fmt.Errorf("JWKS endpoint %s returned no usable RSA keys", v.jwksURL)
	}
	v.mu.Lock()
	v.cache = parsed
	v.cacheAt = time.Now()
	v.mu.Unlock()
	return nil
}

func jwkToPublicKey(k JWKSKey) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		return nil, fmt.Errorf("decode modulus: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil {
		return nil, fmt.Errorf("decode exponent: %w", err)
	}
	e := new(big.Int).SetBytes(eBytes)
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(e.Int64())}, nil
}

// SignToken signs a claims set — dev mode only (no remote JWKS configured).
func (v *JWTVerifier) SignToken(claims JWTClaims) (string, error) {
	v.mu.RLock()
	priv := v.privateKey
	kid := v.kid
	v.mu.RUnlock()
	if priv == nil {
		return "", errors.New("SignToken unavailable: verifier is in JWKS federation mode")
	}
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
