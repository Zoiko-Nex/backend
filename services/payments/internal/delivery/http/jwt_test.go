package http

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// signWith mints an RS256 JWT for the given claims using priv, mirroring the
// identity-tenancy token format. kid/alg are caller-controlled so tests can
// exercise the header validation paths.
func signWith(t *testing.T, priv *rsa.PrivateKey, alg, kid string, claims JWTClaims) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": alg, "typ": "JWT", "kid": kid})
	h := base64.RawURLEncoding.EncodeToString(header)
	c, _ := json.Marshal(claims)
	cb := base64.RawURLEncoding.EncodeToString(c)
	sigInput := h + "." + cb
	hashed := sha256.Sum256([]byte(sigInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, hashed[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return sigInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// TestNewJWTVerifier_FailsClosedWithoutJWKS is the core security regression
// guard: a missing IDENTITY_JWKS_URL must NOT silently fall back to a
// self-signing/self-trusting verifier (the original auth-bypass default).
func TestNewJWTVerifier_FailsClosedWithoutJWKS(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "")
	if _, err := NewJWTVerifier(""); !errors.Is(err, ErrJWKSRequired) {
		t.Fatalf("expected ErrJWKSRequired with no JWKS and no dev opt-in, got %v", err)
	}

	t.Setenv("ALLOW_DEV_JWT", "true")
	if _, err := NewJWTVerifier(""); err != nil {
		t.Fatalf("expected dev fallback to succeed with ALLOW_DEV_JWT=true, got %v", err)
	}
}

func devVerifier(t *testing.T) *JWTVerifier {
	t.Helper()
	t.Setenv("ALLOW_DEV_JWT", "true")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("dev verifier: %v", err)
	}
	return v
}

func TestVerifyToken_RejectsNonRS256(t *testing.T) {
	v := devVerifier(t)
	tok := signWith(t, v.privateKey, "none", v.kid, JWTClaims{Exp: time.Now().Add(time.Hour).Unix()})
	if _, err := v.VerifyToken(tok); !errors.Is(err, ErrInvalidAlg) {
		t.Fatalf("expected ErrInvalidAlg for alg=none, got %v", err)
	}
}

func TestVerifyToken_RejectsExpiredAndNotYetValid(t *testing.T) {
	v := devVerifier(t)
	now := time.Now()

	expired := signWith(t, v.privateKey, "RS256", v.kid, JWTClaims{Exp: now.Add(-time.Minute).Unix()})
	if _, err := v.VerifyToken(expired); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}

	notYet := signWith(t, v.privateKey, "RS256", v.kid, JWTClaims{
		Exp: now.Add(time.Hour).Unix(),
		Nbf: now.Add(time.Minute).Unix(),
	})
	if _, err := v.VerifyToken(notYet); !errors.Is(err, ErrTokenNotYet) {
		t.Fatalf("expected ErrTokenNotYet, got %v", err)
	}
}

func TestVerifyToken_RejectsBadSignature(t *testing.T) {
	v := devVerifier(t)
	// Sign with a DIFFERENT key than the verifier trusts.
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	tok := signWith(t, other, "RS256", v.kid, JWTClaims{Exp: time.Now().Add(time.Hour).Unix()})
	if _, err := v.VerifyToken(tok); !errors.Is(err, ErrInvalidSig) {
		t.Fatalf("expected ErrInvalidSig for foreign key, got %v", err)
	}
}

func TestVerifyToken_EnforcesIssuerAndAudience(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	t.Setenv("JWT_EXPECTED_ISSUER", "identity-tenancy")
	t.Setenv("JWT_EXPECTED_AUDIENCE", "payments")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	exp := time.Now().Add(time.Hour).Unix()

	wrongIss := signWith(t, v.privateKey, "RS256", v.kid, JWTClaims{Exp: exp, Iss: "evil", Aud: "payments"})
	if _, err := v.VerifyToken(wrongIss); !errors.Is(err, ErrInvalidIssuer) {
		t.Fatalf("expected ErrInvalidIssuer, got %v", err)
	}

	wrongAud := signWith(t, v.privateKey, "RS256", v.kid, JWTClaims{Exp: exp, Iss: "identity-tenancy", Aud: "billing"})
	if _, err := v.VerifyToken(wrongAud); !errors.Is(err, ErrInvalidAud) {
		t.Fatalf("expected ErrInvalidAud, got %v", err)
	}

	good := signWith(t, v.privateKey, "RS256", v.kid, JWTClaims{Exp: exp, Iss: "identity-tenancy", Aud: "payments"})
	if _, err := v.VerifyToken(good); err != nil {
		t.Fatalf("expected valid token to pass, got %v", err)
	}
}
