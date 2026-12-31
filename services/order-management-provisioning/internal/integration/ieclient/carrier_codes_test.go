package ieclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// Issue #230: the expected carrier codes ride on the activation, the
// read-only mapping validation carries no Idempotency-Key, and the gateway's
// refusal reason reaches the saga.

type recordedCall struct {
	path, idem, auth string
	body             map[string]any
}

func newRecordingIE(t *testing.T, answer func(path string) (int, string)) (*[]recordedCall, *httptest.Server) {
	var mu sync.Mutex
	calls := &[]recordedCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/token" {
			_ = r.ParseForm()
			tok := map[string]string{"zm-client": jwtFor(zmTenant, zmBrand), "dx-client": jwtFor(dxTenant, dxBrand)}[r.PostForm.Get("client_id")]
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "expires_in": 900})
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		*calls = append(*calls, recordedCall{path: r.URL.Path, idem: r.Header.Get("Idempotency-Key"), auth: r.Header.Get("Authorization"), body: body})
		mu.Unlock()
		status, out := answer(r.URL.Path)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(srv.Close)
	return calls, srv
}

func accepted(string) (int, string) {
	return http.StatusAccepted, `{"response":{"state":"PENDING","confirmed":false,"provider_reference":"ZN0001"},"invocation_id":"inv-1"}`
}

func TestExpectedCodesAreSentOnlyWhenPresent(t *testing.T) {
	calls, srv := newRecordingIE(t, accepted)
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())

	req := activation()
	req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = "SYN-PLAN-1", "SYN-BILL-1"
	if _, err := c.ActivateSIM(context.Background(), zmTenant, zmBrand, req); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ActivateSIM(context.Background(), zmTenant, zmBrand, activation()); err != nil {
		t.Fatal(err)
	}
	with, without := (*calls)[0].body, (*calls)[1].body
	if with["expected_provider_plan"] != "SYN-PLAN-1" || with["expected_provider_billing_code"] != "SYN-BILL-1" {
		t.Fatalf("expected codes not sent: %v", with)
	}
	if _, ok := without["expected_provider_plan"]; ok {
		t.Fatalf("a grandfathered activation carried expected codes: %v", without)
	}
	if _, ok := without["expected_provider_billing_code"]; ok {
		t.Fatalf("a grandfathered activation carried expected codes: %v", without)
	}
}

func TestMappingValidationIsReadOnly(t *testing.T) {
	calls, srv := newRecordingIE(t, func(string) (int, string) {
		return http.StatusOK, `{"result":"MISMATCH","mismatched_fields":["plan"],"provider":"nexus","contract_version":"v1"}`
	})
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	res, err := c.ValidateActivationMapping(context.Background(), dxTenant, dxBrand, activationUC.MappingCheck{
		PlanReference: "dx-plan", BillingReference: "dx-billing", ExpectedProviderPlan: "SYN-PLAN", ExpectedProviderBillingCode: "SYN-BILL",
	})
	if err != nil || res.Result != activationUC.MappingMismatch || len(res.MismatchedFields) != 1 || res.MismatchedFields[0] != "plan" {
		t.Fatalf("validate = %+v, %v", res, err)
	}
	got := (*calls)[0]
	if got.path != "/v1/providers/provisioning/sims/activation-mapping/validate" || got.idem != "" {
		t.Fatalf("validate call = %s (Idempotency-Key %q)", got.path, got.idem)
	}
	if got.auth != "Bearer "+jwtFor(dxTenant, dxBrand) {
		t.Fatalf("validated with another brand's token: %q", got.auth)
	}
	if got.body["plan_reference"] != "dx-plan" || got.body["billing_reference"] != "dx-billing" ||
		got.body["expected_provider_plan"] != "SYN-PLAN" || got.body["expected_provider_billing_code"] != "SYN-BILL" || len(got.body) != 4 {
		t.Fatalf("validate body = %v", got.body)
	}
}

func TestMappingValidationOnAnOlderGatewayIsAnError(t *testing.T) {
	_, srv := newRecordingIE(t, func(string) (int, string) {
		return http.StatusNotFound, `{"code":"NOT_FOUND","message":"no route","retryable":false}`
	})
	c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
	if _, err := c.ValidateActivationMapping(context.Background(), zmTenant, zmBrand, activationUC.MappingCheck{
		PlanReference: "p", BillingReference: "b", ExpectedProviderPlan: "x", ExpectedProviderBillingCode: "y",
	}); err == nil {
		t.Fatal("a gateway without the validate route answered a result")
	}
}

func TestTheGatewaysRefusalReasonIsCarried(t *testing.T) {
	for _, reason := range []string{activationUC.GatewayReasonProviderCodeMismatch, activationUC.GatewayReasonBillingCodeUnverifiable, ""} {
		details := `{}`
		if reason != "" {
			details = `{"reason":"` + reason + `"}`
		}
		_, srv := newRecordingIE(t, func(string) (int, string) {
			return http.StatusBadRequest, `{"code":"INVALID_REQUEST","message":"refused","details":` + details + `,"retryable":false}`
		})
		c := New(srv.URL, srv.URL+"/oauth/v1/token", creds(), srv.Client())
		_, err := c.ActivateSIM(context.Background(), zmTenant, zmBrand, activation())
		var gerr *activationUC.GatewayError
		if !errors.As(err, &gerr) || gerr.Code != "INVALID_REQUEST" || gerr.Reason != reason {
			t.Fatalf("reason %q: err = %#v", reason, err)
		}
	}
}
