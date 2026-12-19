package credential

import (
	"strings"
	"testing"
)

// The submission path and the invocation path must agree on where a secret
// lives. They disagreed once: submission wrote to the derived path while
// invocation read connectors.vault_credential_path, which at registration time
// is only a placeholder — so every provider call failed with "no credential
// found" for an invisible reason. These tests pin the derivation.
func TestVaultPathFor_IsDeterministicAndScoped(t *testing.T) {
	const (
		tenant    = "22222222-2222-2222-2222-222222222222"
		connector = "11111111-1111-1111-1111-111111111111"
	)

	prod := VaultPathFor("zoikonex", tenant, connector, "PRODUCTION")
	again := VaultPathFor("zoikonex", tenant, connector, "PRODUCTION")
	if prod != again {
		t.Fatalf("derivation is not deterministic: %q vs %q", prod, again)
	}
	if prod != "zoikonex/tenants/"+tenant+"/connectors/"+connector+"/production" {
		t.Fatalf("unexpected path shape: %s", prod)
	}

	// Environments must not collide: a sandbox call must not be able to reach a
	// production secret (ED-2026-08 §4.4 keeps them separately scoped).
	sandbox := VaultPathFor("zoikonex", tenant, connector, "SANDBOX")
	if sandbox == prod {
		t.Fatal("sandbox and production resolved to the same path")
	}

	// Tenant isolation is structural, not a filter applied afterwards.
	otherTenant := VaultPathFor("zoikonex", "33333333-3333-3333-3333-333333333333", connector, "PRODUCTION")
	if otherTenant == prod {
		t.Fatal("two tenants resolved to the same path")
	}
	if !strings.Contains(prod, tenant) {
		t.Fatal("the path does not contain the tenant id, so it is not tenant-scoped")
	}

	// A blank mount must not produce a path rooted at the KV root.
	if got := VaultPathFor("", tenant, connector, "PRODUCTION"); !strings.HasPrefix(got, "zoikonex/") {
		t.Fatalf("expected a default mount, got %s", got)
	}
}

func TestMaterial_ValidatePerCredentialType(t *testing.T) {
	cases := []struct {
		name     string
		credType string
		material Material
		wantErr  bool
	}{
		{"api key with value", "API_KEY", Material{Value: "sk_live_x"}, false},
		{"api key without value", "API_KEY", Material{}, true},
		{"hmac with value", "HMAC", Material{Value: "whsec_x"}, false},
		{"hmac without value", "HMAC", Material{HeaderName: "X-Sig"}, true},
		{"oauth2 complete", "OAUTH2_CLIENT_CREDENTIALS",
			Material{ClientID: "id", ClientSecret: "sec", TokenURL: "https://p/token"}, false},
		{"oauth2 missing token url", "OAUTH2_CLIENT_CREDENTIALS",
			Material{ClientID: "id", ClientSecret: "sec"}, true},
		{"oauth2 missing secret", "OAUTH2_CLIENT_CREDENTIALS",
			Material{ClientID: "id", TokenURL: "https://p/token"}, true},
		{"oauth2 plain http token url", "OAUTH2_CLIENT_CREDENTIALS",
			Material{ClientID: "id", ClientSecret: "sec", TokenURL: "http://p/token"}, true},
		{"oauth2 relative token url", "OAUTH2_CLIENT_CREDENTIALS",
			Material{ClientID: "id", ClientSecret: "sec", TokenURL: "/token"}, true},
		{"mtls complete", "MTLS", Material{ClientCert: "cert", ClientKey: "key"}, false},
		{"mtls missing key", "MTLS", Material{ClientCert: "cert"}, true},
		{"unknown type", "MAGIC", Material{Value: "x"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.material.Validate(tc.credType)
			if tc.wantErr && err == nil {
				t.Fatal("expected an error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// Fingerprint and hint are the only things §4.4 permits to be exposed, so
// neither may leak the secret.
func TestFingerprintAndHint_DoNotLeakTheSecret(t *testing.T) {
	secret := "sk_live_51ABCdefGHIjklMNOpqrs"

	fp := Fingerprint(secret)
	if len(fp) != 64 {
		t.Fatalf("expected a 64-char sha256 hex digest, got %d", len(fp))
	}
	if strings.Contains(fp, secret) {
		t.Fatal("the fingerprint contains the secret")
	}
	if fp == Fingerprint(secret+"x") {
		t.Fatal("the fingerprint does not distinguish different secrets")
	}

	hint := HintSuffix(secret)
	if hint != "pqrs" {
		t.Fatalf("expected the last four characters, got %q", hint)
	}
	// A short secret must not have most of itself revealed as a "hint".
	if got := HintSuffix("short"); got != "" {
		t.Fatalf("expected no hint for a short secret, got %q", got)
	}
}

// The write map and the read map must use the same key names, or a credential
// stored today cannot be resolved tomorrow.
func TestMaterialToMap_KeyNamesMatchResolverExpectations(t *testing.T) {
	m := Material{
		Value: "v", HeaderName: "X-Api-Key", Scheme: "Bearer",
		ClientID: "cid", ClientSecret: "csec", TokenURL: "https://p/token", Scope: "read",
		ClientCert: "cert", ClientKey: "key",
	}
	got := m.ToMap()

	for _, key := range []string{
		"value", "header_name", "scheme",
		"client_id", "client_secret", "token_url", "scope",
		"client_cert", "client_key",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("key %q is missing — the resolver reads this name", key)
		}
	}

	// Empty fields are omitted rather than written as empty strings, so a
	// resolved credential does not appear to have an empty API key.
	sparse := Material{Value: "only"}.ToMap()
	if len(sparse) != 1 {
		t.Fatalf("expected only the populated field, got %v", sparse)
	}
}

func TestPrimarySecret_PicksTheIdentifyingField(t *testing.T) {
	if got := (Material{Value: "v", ClientSecret: "cs"}).PrimarySecret(); got != "v" {
		t.Errorf("value should win, got %q", got)
	}
	if got := (Material{ClientSecret: "cs", ClientKey: "ck"}).PrimarySecret(); got != "cs" {
		t.Errorf("client_secret should be used when there is no value, got %q", got)
	}
	if got := (Material{ClientKey: "ck"}).PrimarySecret(); got != "ck" {
		t.Errorf("client_key should be the mTLS fallback, got %q", got)
	}
	if got := (Material{}).PrimarySecret(); got != "" {
		t.Errorf("expected empty for empty material, got %q", got)
	}
}

func TestSSHPasswordNeedsUserAndPasswordAndGetsNoHint(t *testing.T) {
	if err := (Material{Username: "zoiko"}).Validate("SSH_PASSWORD"); err == nil {
		t.Fatal("password missing")
	}
	m := Material{Username: "zoiko", Password: "0123456789abcdef"}
	if err := m.Validate("SSH_PASSWORD"); err != nil {
		t.Fatal(err)
	}
	if DisplayHint(m, "SSH_PASSWORD") != "" || !IsPassword("SSH_PASSWORD") || IsPassword("API_KEY") {
		t.Fatal("an SSH password must never get a display hint")
	}
}
