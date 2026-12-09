package onboarding_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	deliveryhttp "zoikonex/integration-ecosystem/internal/delivery/http"
	domconn "zoikonex/integration-ecosystem/internal/domain/connector"
	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	domonb "zoikonex/integration-ecosystem/internal/domain/onboarding"
	onboardingUC "zoikonex/integration-ecosystem/internal/usecase/onboarding"
)

// A BT credential recorded before the hint correction carries the last four
// characters of apigw-client-id. No API response may show it, without the
// credential being resubmitted and without touching Vault.

// listingCreds lists the records it holds; the shared fake lists nothing.
type listingCreds struct{ *memCredentials }

func (l listingCreds) ListByConnector(_ context.Context, connectorID string) ([]domonb.Credential, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []domonb.Credential
	for _, c := range l.byID {
		if c.ConnectorID == connectorID {
			out = append(out, *c)
		}
	}
	return out, nil
}

const legacyGatewayID = "bt-apigw-client-id-OLD4"

func legacyRecord(id, connectorID, credType, hint string) *domonb.Credential {
	now := time.Now().UTC()
	return &domonb.Credential{
		CredentialID: id, ConnectorID: connectorID, TenantID: tenantID, Environment: "PRODUCTION",
		CredentialType: credType, VaultPath: "zoikonex/tenants/x/connectors/" + connectorID + "/production",
		Fingerprint: domcred.Fingerprint(legacyGatewayID), HintSuffix: hint, Status: domonb.CredActive,
		SubmittedBy: makerID, CreatedAt: now, UpdatedAt: now, Version: 1,
	}
}

func TestLegacyBroadbandHintIsNeverShown(t *testing.T) {
	s := newStack(t, "")
	creds := listingCreds{s.credentials}
	uc := onboardingUC.NewUsecase(creds, s.activations, s.connectors, s.connectorUC,
		s.vault, s.outbox, memTx{}, "zoikonex", nextID, s.testSubs)

	oldHint := legacyGatewayID[len(legacyGatewayID)-4:]
	ctx := context.Background()
	// The BT connector under its own name and under an alias, plus a
	// non-broadband OAuth2 connector whose hint must be unchanged.
	conns := map[string]string{"bt-legacy": "bt-wholesale", "bt-alias": "openreach-reseller-x", "pay-1": "some-psp"}
	for id, provider := range conns {
		kind := "FIXED_BROADBAND"
		if id == "pay-1" {
			kind = "PAYMENT_GATEWAY"
		}
		if err := s.connectors.Create(ctx, &domconn.Connector{ConnectorID: id, TenantID: tenantID, ProviderName: provider,
			ConnectorType: kind, AuthType: "OAUTH2_CLIENT_CREDENTIALS", Status: domconn.StatusActive}); err != nil {
			t.Fatal(err)
		}
		if err := s.credentials.Create(ctx, legacyRecord("cred-"+id, id, "OAUTH2_CLIENT_CREDENTIALS", oldHint)); err != nil {
			t.Fatal(err)
		}
	}
	vaultBefore := len(s.vault.byPath)

	for _, id := range []string{"bt-legacy", "bt-alias"} {
		list, err := uc.ListCredentials(ctx, id)
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: %v %v", id, list, err)
		}
		if list[0].HintSuffix != "" {
			t.Errorf("%s: legacy hint %q returned", id, list[0].HintSuffix)
		}
		// The stored record is not rewritten.
		if s.credentials.byID["cred-"+id].HintSuffix != oldHint {
			t.Errorf("%s: stored record was modified", id)
		}
	}
	if list, _ := uc.ListCredentials(ctx, "pay-1"); len(list) != 1 || list[0].HintSuffix != oldHint {
		t.Errorf("a non-broadband OAuth2 hint changed: %+v", list)
	}
	if len(s.vault.byPath) != vaultBefore {
		t.Error("listing credentials touched Vault")
	}

	// Through the real HTTP credential view.
	handler := deliveryhttp.NewHTTPHandler(slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil, nil, nil, nil, nil, nil, nil, uc, nil, nil, nil, nil, "", nil, nil, nil, nil, nil, nil, nil, nil,
		deliveryhttp.CallbackConfig{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/connectors/{id}/credentials", handler.ListCredentials)
	for _, id := range []string{"bt-legacy", "bt-alias"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/connectors/"+id+"/credentials", nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "cred-"+id) {
			t.Fatalf("%s: status %d body %s", id, rec.Code, body)
		}
		if strings.Contains(body, oldHint) || strings.Contains(body, `"hint"`) {
			t.Errorf("%s: response exposes the legacy hint: %s", id, body)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/connectors/pay-1/credentials", nil))
	if !strings.Contains(rec.Body.String(), `"hint":"••••`+oldHint+`"`) {
		t.Errorf("non-broadband hint missing from the view: %s", rec.Body.String())
	}

	// A resubmission's response follows the same rule.
	cred, err := uc.SubmitCredential(ctx, onboardingUC.SubmitCredentialRequest{
		ConnectorID: "bt-alias", Environment: "PRODUCTION", CredentialType: "OAUTH2_CLIENT_CREDENTIALS",
		Material: btMaterial(), SubmittedBy: makerID,
	})
	if err != nil || cred.HintSuffix != "" {
		t.Errorf("submit response hint %q (%v)", cred.HintSuffix, err)
	}
}
