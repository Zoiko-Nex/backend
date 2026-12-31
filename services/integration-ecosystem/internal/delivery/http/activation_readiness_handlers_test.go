package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Issue #230 deployment gate: GET /v1/providers/provisioning/sims/activation-readiness.
// Synthetic values only.

const readinessPath = "/v1/providers/provisioning/sims/activation-readiness"

func readinessServe(srv *HTTPServer, token, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, req)
	return rec
}

func readyAnswer() *pc.SIMActivationReadiness {
	ok := domcred.StoreCheck{Status: domcred.CheckOK}
	return &pc.SIMActivationReadiness{
		Ready: true, Connector: pc.ReadinessConnectorOK, Adapter: pc.ReadinessAdapterOK, Activation: pc.ActivationSupported,
		CredentialStore: domcred.StoreReadiness{Backend: domcred.BackendVault, Token: ok, Permission: ok, Secret: ok},
		Provider:        "nexus", ContractVersion: pc.ContractVersion,
	}
}

func TestActivationReadinessRoute(t *testing.T) {
	gw := &fakeProviderGateway{readiness: readyAnswer()}
	srv, v := bbServer(t, gw)

	// No Idempotency-Key and no body: the route is read-only.
	rec := readinessServe(srv, isoToken(t, v, "integration:provider:invoke"), http.MethodGet, readinessPath, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
	}
	var out pc.SIMActivationReadiness
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.Ready || out.CredentialStore.Secret.Status != domcred.CheckOK {
		t.Fatalf("answer = %s", rec.Body)
	}
	if gw.readinessCalls != 1 {
		t.Fatalf("gateway called %d times", gw.readinessCalls)
	}

	for name, token := range map[string]string{
		"no scope":         isoToken(t, v),
		"connector invoke": isoToken(t, v, "integration:connector:invoke"),
		"catalogue scope":  isoToken(t, v, "catalogue:carrier_codes:read"),
	} {
		gw.readinessCalls = 0
		rec := readinessServe(srv, token, http.MethodGet, readinessPath, nil)
		if rec.Code != http.StatusForbidden || gw.readinessCalls != 0 {
			t.Errorf("%s: status = %d, gateway calls = %d; want 403 and none", name, rec.Code, gw.readinessCalls)
		}
	}

	// Only GET is routed.
	rec = readinessServe(srv, isoToken(t, v, "integration:provider:invoke"), http.MethodPost, readinessPath, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status = %d, want 405", rec.Code)
	}
	// An unregistered path under the same prefix is a plain 404 for an
	// authenticated caller: this is the preflight's control probe.
	rec = readinessServe(srv, isoToken(t, v, "integration:provider:invoke"), http.MethodGet,
		"/v1/providers/provisioning/sims/zn-preflight-no-such-route", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("control path: status = %d, want 404", rec.Code)
	}
}

// A not-ready answer is still 200: the fields carry the verdict.
func TestActivationReadinessNotReadyIsAnAnswer(t *testing.T) {
	answer := readyAnswer()
	answer.Ready, answer.Activation = false, pc.ActivationBillingCodeUnverifiable
	gw := &fakeProviderGateway{readiness: answer}
	srv, v := bbServer(t, gw)
	rec := readinessServe(srv, isoToken(t, v, "integration:provider:invoke"), http.MethodGet, readinessPath, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var out pc.SIMActivationReadiness
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Ready || out.Activation != pc.ActivationBillingCodeUnverifiable {
		t.Fatalf("answer = %s", rec.Body)
	}
}

func TestActivationReadinessWithoutGateway(t *testing.T) {
	h := provHandler(nil)
	h.providerGateway = nil
	rec := httptest.NewRecorder()
	h.GetSIMActivationReadiness(rec, httptest.NewRequest(http.MethodGet, readinessPath, nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 GATEWAY_NOT_CONFIGURED", rec.Code)
	}
}
