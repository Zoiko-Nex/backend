package http

import (
	"testing"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// The HTTP request struct must be able to express every credential type the
// domain validates, or a type is unreachable through the API while looking
// supported everywhere else.
//
// JWT_PASSWORD_GRANT was exactly that: Material.Validate requires Username,
// Password and LoginURL, the handler's request struct carried none of them, and
// the only carrier adapter that ships (Nexus) speaks that grant. Every
// submission failed with "username and password are required" regardless of
// what the caller sent, so carrier onboarding could not complete.
func TestMaterialSupportsEveryValidatedCredentialType(t *testing.T) {
	cases := []struct {
		credentialType string
		material       domcred.Material
	}{
		{"API_KEY", domcred.Material{Value: "sk_live_x"}},
		{"HMAC", domcred.Material{Value: "shared-secret"}},
		{"OAUTH2_CLIENT_CREDENTIALS", domcred.Material{
			ClientID: "id", ClientSecret: "secret", TokenURL: "https://provider.example/token",
		}},
		{"MTLS", domcred.Material{ClientCert: "-----BEGIN CERTIFICATE-----", ClientKey: "-----BEGIN KEY-----"}},
		{"JWT_PASSWORD_GRANT", domcred.Material{
			Username: "zoiko-ops", Password: "s3cret", LoginURL: "https://api.nexus.mvnoc.ai/login",
		}},
	}

	for _, tc := range cases {
		t.Run(tc.credentialType, func(t *testing.T) {
			if err := tc.material.Validate(tc.credentialType); err != nil {
				t.Fatalf("%s is not submittable: %v", tc.credentialType, err)
			}
		})
	}
}

// A JWT_PASSWORD_GRANT credential has no Value and no ClientSecret, so the
// fingerprint and display hint must come from the password. Without that every
// such credential fingerprints identically, and the console shows the same hint
// for all of them.
func TestJWTPasswordGrantFingerprintsOnPassword(t *testing.T) {
	a := domcred.Material{Username: "ops", Password: "first", LoginURL: "https://x.example/login"}
	b := domcred.Material{Username: "ops", Password: "second", LoginURL: "https://x.example/login"}

	if a.PrimarySecret() == "" {
		t.Fatal("a JWT_PASSWORD_GRANT credential produced an empty primary secret")
	}
	if a.PrimarySecret() == b.PrimarySecret() {
		t.Fatal("two different passwords produced the same primary secret")
	}
}

// Each type states which fields it needs; a half-supplied credential must be
// refused at submission rather than failing on the first real provider call.
func TestIncompleteCredentialsAreRefused(t *testing.T) {
	cases := []struct {
		name           string
		credentialType string
		material       domcred.Material
	}{
		{"jwt without login url", "JWT_PASSWORD_GRANT", domcred.Material{Username: "ops", Password: "s3cret"}},
		{"jwt without password", "JWT_PASSWORD_GRANT", domcred.Material{Username: "ops", LoginURL: "https://x.example/login"}},
		{"api key without value", "API_KEY", domcred.Material{}},
		{"oauth without token url", "OAUTH2_CLIENT_CREDENTIALS", domcred.Material{ClientID: "id", ClientSecret: "s"}},
		{"mtls without key", "MTLS", domcred.Material{ClientCert: "cert"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.material.Validate(tc.credentialType); err == nil {
				t.Fatal("an incomplete credential was accepted")
			}
		})
	}
}
