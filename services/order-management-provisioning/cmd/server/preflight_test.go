package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Issue #230: the preflight verifies identity-issued tokens with the service's
// own JWKS verifier. These tests sign synthetic tokens with a throwaway key.

func jwksServer(t *testing.T, pub *rsa.PublicKey, kid string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func sign(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	c, _ := json.Marshal(claims)
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestJWKSVerifierMapsIdentityClaims(t *testing.T) {
	t.Setenv("JWT_EXPECTED_ISSUER", "https://identity.example.test")
	t.Setenv("JWT_EXPECTED_AUDIENCE", "https://api.example.test")
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	v, err := newJWKSVerifier(jwksServer(t, &key.PublicKey, "k1"))
	if err != nil {
		t.Fatal(err)
	}
	good := map[string]any{
		"iss": "https://identity.example.test", "aud": "https://api.example.test",
		"exp": time.Now().Add(10 * time.Minute).Unix(), "tenant_id": "a1000000-0000-4000-8000-00000000000a",
		"brand_id": "b1000000-0000-4000-8000-00000000000a", "identity_type": "Machine",
		"roles": []string{"catalogue:carrier_codes:read"},
	}
	c, err := v.Verify(sign(t, key, "k1", good))
	if err != nil {
		t.Fatalf("valid token refused: %v", err)
	}
	if c.Iss != good["iss"] || c.Aud != good["aud"] || c.TenantID != good["tenant_id"] || c.BrandID != good["brand_id"] ||
		c.IdentityType != "Machine" || len(c.Roles) != 1 || c.Roles[0] != "catalogue:carrier_codes:read" {
		t.Fatalf("claims not mapped: %+v", c)
	}

	with := func(k string, val any) map[string]any {
		m := map[string]any{}
		for kk, vv := range good {
			m[kk] = vv
		}
		m[k] = val
		return m
	}
	for name, tok := range map[string]string{
		"another key's signature": sign(t, other, "k1", good),
		"unknown kid":             sign(t, key, "k2", good),
		"expired":                 sign(t, key, "k1", with("exp", time.Now().Add(-time.Minute).Unix())),
		"wrong issuer":            sign(t, key, "k1", with("iss", "https://elsewhere.test")),
		"wrong audience":          sign(t, key, "k1", with("aud", "other")),
		"malformed":               "not-a-token",
	} {
		if _, err := v.Verify(tok); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestJWKSVerifierNeverFallsBackToADevelopmentKey(t *testing.T) {
	t.Setenv("ALLOW_DEV_JWT", "true")
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	v, err := newJWKSVerifier(jwksServer(t, &key.PublicKey, "k1"))
	if err != nil {
		t.Fatal(err)
	}
	if jv := v.(jwksVerifier); jv.v == nil {
		t.Fatal("no verifier")
	}
	// A token from a key the JWKS does not publish is refused even with the
	// development switch on: a JWKS URL is set, so no self-minted key exists.
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	tok := sign(t, other, "zoikonex-order-dev-key", map[string]any{"exp": time.Now().Add(time.Minute).Unix()})
	if _, err := v.Verify(tok); err == nil {
		t.Fatal("token from an unpublished key accepted")
	}
}
