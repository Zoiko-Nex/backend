package credential

import (
	"strings"
	"testing"
)

func jwtGrantMaterial() Material {
	return Material{
		Username: "zoiko_api_user",
		Password: "a-rotated-password-value",
		LoginURL: "https://api.nexus.mvnoc.ai/auth/login",
	}
}

// TestJWTPasswordGrantValidation: a half-supplied credential is refused at
// submission rather than surfacing later as a confusing provider 401.
func TestJWTPasswordGrantValidation(t *testing.T) {
	if err := jwtGrantMaterial().Validate("JWT_PASSWORD_GRANT"); err != nil {
		t.Fatalf("a complete credential was refused: %v", err)
	}

	for name, mutate := range map[string]func(*Material){
		"no username":  func(m *Material) { m.Username = "" },
		"no password":  func(m *Material) { m.Password = "" },
		"no login url": func(m *Material) { m.LoginURL = "" },
	} {
		t.Run(name, func(t *testing.T) {
			m := jwtGrantMaterial()
			mutate(&m)
			if err := m.Validate("JWT_PASSWORD_GRANT"); err == nil {
				t.Fatal("an incomplete credential was accepted")
			}
		})
	}
}

// TestJWTGrantIsNotConfusableWithOtherTypes: submitting username/password under
// the wrong credential_type must fail, not half-work. Recording it as
// OAUTH2_CLIENT_CREDENTIALS would make the registry describe a protocol the
// adapter does not speak (INT-SEC-002).
func TestJWTGrantIsNotConfusableWithOtherTypes(t *testing.T) {
	m := jwtGrantMaterial()
	for _, wrongType := range []string{"API_KEY", "HMAC", "OAUTH2_CLIENT_CREDENTIALS", "MTLS"} {
		if err := m.Validate(wrongType); err == nil {
			t.Errorf("username/password material was accepted as %s", wrongType)
		}
	}

	// And the converse: an OAuth credential is not a password grant.
	oauth := Material{ClientID: "id", ClientSecret: "secret", TokenURL: "https://x/token"}
	if err := oauth.Validate("JWT_PASSWORD_GRANT"); err == nil {
		t.Error("OAuth material was accepted as JWT_PASSWORD_GRANT")
	}
}

// TestPrimarySecretFindsThePassword is the trap worth pinning. PrimarySecret
// feeds both the fingerprint and the display hint, and it checked Value, then
// ClientSecret, then ClientKey. A password-grant credential populates none of
// those, so every such credential would have fingerprinted identically — over
// the empty string — and an operator could not tell which of two credentials
// was installed.
func TestPrimarySecretFindsThePassword(t *testing.T) {
	m := jwtGrantMaterial()

	if got := m.PrimarySecret(); got != m.Password {
		t.Fatalf("PrimarySecret returned %q, not the password", got)
	}
	if Fingerprint(m.PrimarySecret()) == Fingerprint("") {
		t.Fatal("the credential fingerprints as the empty string")
	}

	// Two different passwords must not collide.
	other := jwtGrantMaterial()
	other.Password = "a-different-rotated-password"
	if Fingerprint(m.PrimarySecret()) == Fingerprint(other.PrimarySecret()) {
		t.Fatal("two different passwords produced the same fingerprint")
	}
}

// TestJWTGrantMaterialRoundTrips: written to Vault under keys the resolver reads
// back. Without this the material would store and never resolve, which fails at
// the first provider call rather than at submission.
func TestJWTGrantMaterialRoundTrips(t *testing.T) {
	stored := jwtGrantMaterial().ToMap()

	for _, key := range []string{"username", "password", "login_url"} {
		if stored[key] == "" {
			t.Errorf("%s is not persisted, so it cannot be resolved at call time", key)
		}
	}

	// Nothing belonging to another mechanism should be along for the ride.
	for _, key := range []string{"value", "client_id", "client_secret", "token_url", "client_cert", "client_key"} {
		if _, present := stored[key]; present {
			t.Errorf("%s was written for a password-grant credential", key)
		}
	}
}

// TestVaultPathIsTenantScoped is the property that makes one shared connector
// safe for several tenants: the path is derived, never supplied, and the tenant
// is in it. Confirms the doc's "reuse the existing tenant/connector Vault
// system" needs no new policy.
func TestVaultPathIsTenantScoped(t *testing.T) {
	zoiko := VaultPathFor("", "tenant-zoiko", "conn-nexus", "PRODUCTION")
	driverx := VaultPathFor("", "tenant-driverx", "conn-nexus", "PRODUCTION")

	if zoiko == driverx {
		t.Fatal("two tenants on one connector resolve to the same vault path")
	}
	if !strings.Contains(zoiko, "tenants/tenant-zoiko/") {
		t.Errorf("tenant is not in the path: %s", zoiko)
	}

	// Environment separates too: a sandbox credential must not be readable on
	// the production path (INT-LCM-009/010).
	sandbox := VaultPathFor("", "tenant-zoiko", "conn-nexus", "SANDBOX")
	if sandbox == zoiko {
		t.Fatal("sandbox and production share a vault path")
	}
}

func TestJWTPasswordGrantRequiresHTTPSLogin(t *testing.T) {
	for _, loginURL := range []string{"http://api.nexus.mvnoc.ai/auth/login", "api.nexus.mvnoc.ai/auth/login", "https:///login"} {
		m := Material{Username: "u", Password: "p", LoginURL: loginURL}
		if err := m.Validate("JWT_PASSWORD_GRANT"); err == nil {
			t.Errorf("login_url %q was accepted; the password would not be protected in transit", loginURL)
		}
	}
}
