package http

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A token is trusted only after its signature checks out, and then only when
// it is current and names the expected issuer and audience.
func TestVerifyTokenClaims(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	t.Setenv("JWT_EXPECTED_ISSUER", "https://identity.zoikonex.com")
	t.Setenv("JWT_EXPECTED_AUDIENCE", "https://api.zoikonex.com")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	now := time.Now()
	valid := func() JWTClaims {
		return JWTClaims{Sub: "user-1", TenantID: "t1", Iat: now.Unix(), Exp: now.Add(time.Minute).Unix(),
			Iss: "https://identity.zoikonex.com", Aud: "https://api.zoikonex.com"}
	}
	for _, c := range []struct {
		name   string
		change func(*JWTClaims)
		want   error
	}{
		{"valid", func(*JWTClaims) {}, nil},
		{"expired", func(c *JWTClaims) { c.Exp = now.Add(-time.Minute).Unix() }, ErrTokenExpired},
		{"not yet valid", func(c *JWTClaims) { c.Nbf = now.Add(time.Hour).Unix() }, ErrTokenNotYet},
		{"wrong issuer", func(c *JWTClaims) { c.Iss = "https://other.example" }, ErrInvalidIssuer},
		{"no issuer", func(c *JWTClaims) { c.Iss = "" }, ErrInvalidIssuer},
		{"wrong audience", func(c *JWTClaims) { c.Aud = "https://other.example" }, ErrInvalidAud},
	} {
		t.Run(c.name, func(t *testing.T) {
			claims := valid()
			c.change(&claims)
			tok, err := v.SignToken(claims)
			if err != nil {
				t.Fatalf("sign: %v", err)
			}
			_, err = v.VerifyToken(tok)
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

// A forged token is refused as invalid before its claims are looked at: an
// expired forgery must not be reported as merely expired.
func TestVerifyTokenChecksSignatureFirst(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	v, err := NewJWTVerifier("")
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	tok, err := v.SignToken(JWTClaims{Sub: "user-1", Exp: time.Now().Add(-time.Minute).Unix()})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	parts := strings.Split(tok, ".")
	forged := parts[0] + "." + parts[1] + "." + strings.Repeat("A", len(parts[2]))
	if _, err := v.VerifyToken(forged); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("got %v, want %v", err, ErrTokenInvalid)
	}
}
