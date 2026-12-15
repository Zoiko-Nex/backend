package onboarding_test

import (
	"context"
	"strings"
	"testing"

	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

// Credential hints and fingerprints for an OAuth2 credential that also holds
// BT's apigw-client-id in Value (issue #69, stage 3 corrections).

const (
	btClientID     = "bt-oauth-client-id"
	btClientSecret = "bt-oauth-client-secret-S3C9"
	btGatewayID    = "bt-apigw-client-id-GW77"
)

func submitBT(t *testing.T, s *stack, connectorID string, m domcred.Material) (hint, fingerprint string) {
	t.Helper()
	cred, err := s.onboardingUC.SubmitCredential(context.Background(), onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: "OAUTH2_CLIENT_CREDENTIALS",
		Material: m, SubmittedBy: makerID,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return cred.HintSuffix, cred.Fingerprint
}

func btMaterial() domcred.Material {
	return domcred.Material{ClientID: btClientID, ClientSecret: btClientSecret,
		TokenURL: "https://bt.example.invalid/oauth/accesstoken", Value: btGatewayID, HeaderName: "apigw-client-id"}
}

func TestBTCredentialHintAndFingerprint(t *testing.T) {
	s := newStack(t, "")
	connectorID := nextID()
	if err := s.connectors.Create(context.Background(), &domconn.Connector{ConnectorID: connectorID, TenantID: tenantID,
		ProviderName: "bt-wholesale", ConnectorType: "FIXED_BROADBAND", AuthType: "OAUTH2_CLIENT_CREDENTIALS",
		Status: domconn.StatusDraft}); err != nil {
		t.Fatal(err)
	}

	base := btMaterial()
	hint, fp := submitBT(t, s, connectorID, base)

	// No hint is returned for a broadband OAuth2 credential. What is stored
	// is the client secret's, never any part of the gateway id.
	if hint != "" {
		t.Errorf("returned hint %q", hint)
	}
	for _, c := range s.credentials.byID {
		if c.HintSuffix != btClientSecret[len(btClientSecret)-4:] || strings.Contains(btGatewayID, c.HintSuffix) {
			t.Errorf("stored hint %q", c.HintSuffix)
		}
	}
	for _, secret := range []string{btClientSecret, btGatewayID, btClientID} {
		if strings.Contains(fp, secret) {
			t.Errorf("fingerprint holds raw material")
		}
	}
	// The gateway id still reaches Vault as onboarding stores it.
	stored := s.vault.byPath[domcred.VaultPathFor("zoikonex", tenantID, connectorID, "production")]
	if stored == nil || stored.Value != btGatewayID || stored.HeaderName != "apigw-client-id" || stored.ClientSecret != btClientSecret {
		t.Errorf("stored credential = %+v", stored)
	}

	rotated := map[string]domcred.Material{}
	m := base
	m.ClientSecret = "bt-oauth-client-secret-R0T8"
	rotated["client secret"] = m
	m = base
	m.Value = "bt-apigw-client-id-NEW1"
	rotated["gateway id"] = m
	m = base
	m.ClientID = "bt-oauth-client-id-2"
	rotated["client id"] = m
	for name, mat := range rotated {
		h2, fp2 := submitBT(t, s, connectorID, mat)
		if fp2 == fp {
			t.Errorf("rotating the %s left the fingerprint unchanged", name)
		}
		if h2 != "" {
			t.Errorf("rotating the %s: hint %q returned", name, h2)
		}
	}
	// Same material, same fingerprint.
	if _, again := submitBT(t, s, connectorID, base); again != fp {
		t.Error("the fingerprint is not deterministic")
	}
}

// Credentials with a single secret keep exactly the fingerprint and hint they
// had before.
func TestSingleSecretCredentialsKeepTheirFingerprintAndHint(t *testing.T) {
	cases := []struct {
		kind   string
		m      domcred.Material
		secret string
	}{
		{"API_KEY", domcred.Material{Value: "sk_live_abcdefghijklmnop", HeaderName: "X-Api-Key"}, "sk_live_abcdefghijklmnop"},
		{"HMAC", domcred.Material{Value: "hmac-shared-secret-0001"}, "hmac-shared-secret-0001"},
		{"JWT_PASSWORD_GRANT", domcred.Material{Username: "u", Password: "nexus-password-0042", LoginURL: "https://nexus.example.invalid/login"}, "nexus-password-0042"},
		{"OAUTH2_CLIENT_CREDENTIALS", domcred.Material{ClientID: "cid", ClientSecret: "oauth-only-secret-7777", TokenURL: "https://idp.example.invalid/token"}, "oauth-only-secret-7777"},
	}
	for _, tc := range cases {
		s := newStack(t, "")
		connectorID := nextID()
		if err := s.connectors.Create(context.Background(), &domconn.Connector{ConnectorID: connectorID, TenantID: tenantID,
			ProviderName: "p", ConnectorType: "PAYMENT_GATEWAY", AuthType: tc.kind, Status: domconn.StatusDraft}); err != nil {
			t.Fatal(err)
		}
		cred, err := s.onboardingUC.SubmitCredential(context.Background(), onboardingUC.SubmitCredentialRequest{
			ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: tc.kind, Material: tc.m, SubmittedBy: makerID,
		})
		if err != nil {
			t.Fatalf("%s: %v", tc.kind, err)
		}
		wantHint := domcred.HintSuffix(tc.secret)
		if tc.kind == "JWT_PASSWORD_GRANT" {
			wantHint = ""
		}
		if cred.Fingerprint != domcred.Fingerprint(tc.secret) || cred.HintSuffix != wantHint {
			t.Errorf("%s: fingerprint or hint changed (hint %q)", tc.kind, cred.HintSuffix)
		}
	}
}

// A password never yields a hint, whether stored now or carried by an older
// record, because no part of a password should reach the screen.
func TestPasswordCredentialShowsNoHint(t *testing.T) {
	s := newStack(t, "")
	ctx := context.Background()
	connectorID := nextID()
	if err := s.connectors.Create(ctx, &domconn.Connector{ConnectorID: connectorID, TenantID: tenantID,
		ProviderName: "p", ConnectorType: "MVNE_PLATFORM", AuthType: "JWT_PASSWORD_GRANT", Status: domconn.StatusDraft}); err != nil {
		t.Fatal(err)
	}
	cred, err := s.onboardingUC.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: connectorID, Environment: "PRODUCTION", CredentialType: "JWT_PASSWORD_GRANT",
		Material:    domcred.Material{Username: "u", Password: "long-enough-password-Q7x!", LoginURL: "https://nexus.example.invalid/login"},
		SubmittedBy: makerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cred.HintSuffix != "" {
		t.Fatalf("stored hint %q", cred.HintSuffix)
	}
	// An older record still carrying a suffix is not shown.
	s.credentials.byID[cred.CredentialID].HintSuffix = "Q7x!"
	uc := onboardingUC.NewUsecase(listingCreds{s.credentials}, s.activations, s.connectors, s.connectorUC,
		s.vault, s.outbox, memTx{}, "zoikonex", nextID, s.testSubs)
	list, err := uc.ListCredentials(ctx, connectorID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	if list[0].HintSuffix != "" {
		t.Fatalf("listed hint %q", list[0].HintSuffix)
	}
}
