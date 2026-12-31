package http

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Issue #230: POST /v1/providers/provisioning/sims/activation-mapping/validate
// and the stable reason on an activation refusal. Synthetic values only.

const validatePath = "/v1/providers/provisioning/sims/activation-mapping/validate"

const validateBody = `{"plan_reference":"zm-unlimited","billing_reference":"zm-retail",` +
	`"expected_provider_plan":"ZM_PLAN_1","expected_provider_billing_code":"ZMB01"}`

func TestValidateActivationMappingRoute(t *testing.T) {
	gw := &fakeProviderGateway{validateResult: &pc.SIMActivationMappingResult{
		Result: pc.MappingMatch, MismatchedFields: []string{}, Provider: "nexus", ContractVersion: pc.ContractVersion,
	}}
	srv, v := bbServer(t, gw)

	// No Idempotency-Key: the route is read-only and not idempotency-wrapped.
	rec := bbServe(srv, isoToken(t, v, "integration:provider:invoke"), validatePath, validateBody, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
	}
	var out pc.SIMActivationMappingResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Result != pc.MappingMatch {
		t.Fatalf("answer = %s", rec.Body)
	}
	if gw.validateReq == nil || gw.validateReq.ExpectedProviderPlan != "ZM_PLAN_1" || gw.validateReq.PlanReference != "zm-unlimited" {
		t.Fatalf("request not carried: %+v", gw.validateReq)
	}

	for name, token := range map[string]string{
		"no scope":           isoToken(t, v),
		"connector invoke":   isoToken(t, v, "integration:connector:invoke"),
		"mapping read/write": isoToken(t, v, "integration:mapping:write"),
	} {
		gw.validateReq = nil
		rec := bbServe(srv, token, validatePath, validateBody, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403", name, rec.Code)
		}
		if gw.validateReq != nil {
			t.Errorf("%s: reached the gateway", name)
		}
	}
}

func TestValidateActivationMappingRefusesUnknownFields(t *testing.T) {
	gw := &fakeProviderGateway{validateResult: &pc.SIMActivationMappingResult{Result: pc.MappingMatch}}
	srv, v := bbServer(t, gw)
	body := strings.TrimSuffix(validateBody, "}") + `,"tenant_id":"a1000000-0000-4000-8000-000000000099"}`
	rec := bbServe(srv, isoToken(t, v, "integration:provider:invoke"), validatePath, body, nil)
	if rec.Code != http.StatusBadRequest || gw.validateReq != nil {
		t.Fatalf("status = %d, reached gateway = %v", rec.Code, gw.validateReq != nil)
	}
}

func TestValidateActivationMappingCanonicalErrors(t *testing.T) {
	for code, want := range map[pc.ErrorCode]int{
		pc.ErrCodeInvalidRequest:      http.StatusBadRequest,
		pc.ErrCodeUnsupported:         http.StatusNotImplemented,
		pc.ErrCodeProviderUnavailable: http.StatusBadGateway,
	} {
		gw := &fakeProviderGateway{validateErr: pc.NewError(code, "refused", "", "")}
		srv, v := bbServer(t, gw)
		rec := bbServe(srv, isoToken(t, v, "integration:provider:invoke"), validatePath, validateBody, nil)
		if rec.Code != want {
			t.Errorf("%s: status = %d, want %d", code, rec.Code, want)
		}
	}
}

// A refusal with a reason carries it in details.reason, which callers may
// branch on; one without a reason carries none.
func TestActivateSIMRefusalCarriesTheStableReason(t *testing.T) {
	gw := &fakeProviderGateway{err: pc.NewReasonedError(pc.ErrCodeInvalidRequest, pc.ReasonProviderCodeMismatch, "provider code mapping mismatch")}
	rec := activationRequest(t, gw.ActivateSIMHandler(), "tenant-a", activateBody, "key-1")
	var out struct {
		Code    string         `json:"code"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusBadRequest || out.Code != "INVALID_REQUEST" || out.Details["reason"] != pc.ReasonProviderCodeMismatch {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}

	gw = &fakeProviderGateway{err: pc.NewError(pc.ErrCodeInvalidRequest, "plain", "", "")}
	rec = activationRequest(t, gw.ActivateSIMHandler(), "tenant-a", activateBody, "key-1")
	if strings.Contains(rec.Body.String(), `"reason"`) {
		t.Fatalf("a refusal without a reason carries one: %s", rec.Body)
	}
}

// The expected codes in an activation request reach the gateway.
func TestActivateSIMCarriesExpectedCodes(t *testing.T) {
	gw := &fakeProviderGateway{err: pc.NewError(pc.ErrCodeInvalidRequest, "stop", "", "")}
	body := strings.TrimSuffix(activateBody, "}") + `,"expected_provider_plan":"ZM_PLAN_1","expected_provider_billing_code":"ZMB01"}`
	activationRequest(t, gw.ActivateSIMHandler(), "tenant-a", body, "key-1")
	if gw.gotActivate == nil || gw.gotActivate.ExpectedProviderPlan != "ZM_PLAN_1" || gw.gotActivate.ExpectedProviderBillingCode != "ZMB01" {
		t.Fatalf("expected codes not carried: %+v", gw.gotActivate)
	}
}
