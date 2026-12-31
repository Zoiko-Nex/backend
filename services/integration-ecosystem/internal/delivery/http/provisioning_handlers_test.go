package http

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/delivery/http/mapper"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// HTTP tests for the canonical provisioning reads. The gateway is faked; what is
// under test is the wire: identifiers masked, UNKNOWN never upgraded, the
// provisioning status mapping, and the tenant coming only from the request
// context the auth middleware populated.

const (
	fullMSISDN = "12065550100"
	fullICCID  = "8901260123456789012"
	fullIMEI   = "356938035643809"
)

type fakeProviderGateway struct {
	result    *providergatewayUC.Result
	err       error
	gotTenant string
	gotSub    *pc.SubscriberGetRequest
	gotDevice *pc.DeviceGetRequest
	// SIM activation (activation_handlers_test.go).
	gotActivate *pc.SIMActivateRequest
	gotChange   *pc.LineChangeRequest
	gotStatus   *pc.ActivationStatusRequest
	status      *pc.ActivationStatus
	// Activation mapping validation (issue #230).
	validateReq    *pc.SIMActivationMappingCheck
	validateResult *pc.SIMActivationMappingResult
	validateErr    error
	// Activation readiness (issue #230 deployment gate).
	readiness      *pc.SIMActivationReadiness
	readinessErr   error
	readinessCalls int
}

func (f *fakeProviderGateway) SIMActivationReadiness(ctx context.Context) (*pc.SIMActivationReadiness, error) {
	f.gotTenant = postgres.GetTenantID(ctx)
	f.readinessCalls++
	return f.readiness, f.readinessErr
}

func (f *fakeProviderGateway) ChangeLine(ctx context.Context, req *pc.LineChangeRequest) (*providergatewayUC.Result, error) {
	f.gotTenant, f.gotChange = postgres.GetTenantID(ctx), req
	return f.result, f.err
}

func (f *fakeProviderGateway) LineChangeStatus(ctx context.Context, _ *pc.LineChangeStatusRequest) (*pc.ActivationStatus, error) {
	f.gotTenant = postgres.GetTenantID(ctx)
	return f.status, f.err
}

func (f *fakeProviderGateway) ActivateSIM(ctx context.Context, req *pc.SIMActivateRequest) (*providergatewayUC.Result, error) {
	f.gotTenant, f.gotActivate = postgres.GetTenantID(ctx), req
	return f.result, f.err
}
func (f *fakeProviderGateway) ValidateSIMActivationMapping(ctx context.Context, req *pc.SIMActivationMappingCheck) (*pc.SIMActivationMappingResult, error) {
	f.validateReq = req
	if f.validateErr != nil {
		return nil, f.validateErr
	}
	return f.validateResult, nil
}

func (f *fakeProviderGateway) ActivationStatus(ctx context.Context, req *pc.ActivationStatusRequest) (*pc.ActivationStatus, error) {
	f.gotTenant, f.gotStatus = postgres.GetTenantID(ctx), req
	return f.status, f.err
}

func (f *fakeProviderGateway) Authorize(context.Context, *pc.PaymentAuthorizeRequest) (*providergatewayUC.Result, error) {
	return nil, nil
}
func (f *fakeProviderGateway) CalculateTax(context.Context, *pc.TaxCalculateRequest) (*providergatewayUC.Result, error) {
	return nil, nil
}
func (f *fakeProviderGateway) GetESIMCode(context.Context, *pc.ESIMCodeRequest) (*providergatewayUC.Result, error) {
	return f.result, f.err
}

func (f *fakeProviderGateway) GetSubscriberUsage(context.Context, *pc.SubscriberUsageRequest) (*providergatewayUC.Result, error) {
	return nil, pc.NewError(pc.ErrCodeUnsupported, "not used", "", "")
}

func (f *fakeProviderGateway) GetSubscriber(ctx context.Context, req *pc.SubscriberGetRequest) (*providergatewayUC.Result, error) {
	f.gotTenant, f.gotSub = postgres.GetTenantID(ctx), req
	return f.result, f.err
}
func (f *fakeProviderGateway) GetDevice(ctx context.Context, req *pc.DeviceGetRequest) (*providergatewayUC.Result, error) {
	f.gotTenant, f.gotDevice = postgres.GetTenantID(ctx), req
	return f.result, f.err
}

func provHandler(gw providergatewayUC.Usecase) *HTTPHandler {
	return &HTTPHandler{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), providerGateway: gw}
}

func postJSON(t *testing.T, h http.HandlerFunc, tenant, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/providers/provisioning/subscribers/lookup", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), postgres.TenantIDKey, tenant))
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func subscriberResult(state pc.ServiceState) *providergatewayUC.Result {
	return &providergatewayUC.Result{
		Response: &pc.SubscriberGetResponse{
			Subscriber:        pc.SubscriberRef{MSISDN: fullMSISDN, ICCID: fullICCID},
			State:             state,
			ProviderReference: "NX-" + fullMSISDN,
			Device:            &pc.DeviceInfo{IMEI: fullIMEI, NetworkCompatible: pc.CapableYes},
		},
		Provider: "nexus", ProviderAPIVersion: "v1", ContractVersion: pc.ContractVersion,
		InvocationID: "inv_1", Attempts: 1, DurationMs: 50,
	}
}

func TestSubscriberLookupReturnsMaskedCanonicalState(t *testing.T) {
	gw := &fakeProviderGateway{result: subscriberResult(pc.ServiceActive)}
	rec := postJSON(t, provHandler(gw).GetProvisioningSubscriber, "tenant-a",
		`{"subscriber":{"msisdn":"`+fullMSISDN+`"}}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if gw.gotTenant != "tenant-a" {
		t.Errorf("gateway saw tenant %q; the tenant must come from the authenticated context", gw.gotTenant)
	}
	if gw.gotSub == nil || gw.gotSub.Subscriber.MSISDN != fullMSISDN {
		t.Errorf("request not passed through: %+v", gw.gotSub)
	}

	body := rec.Body.String()
	for _, full := range []string{fullMSISDN, fullICCID, fullIMEI} {
		if strings.Contains(body, full) {
			t.Errorf("full identifier %s reached the response: %s", full, body)
		}
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	resp := out["response"].(map[string]any)
	if resp["state"] != "ACTIVE" {
		t.Errorf("state = %v", resp["state"])
	}
	if sub := resp["subscriber"].(map[string]any); sub["msisdn_last4"] != "0100" || sub["iccid_last4"] != "9012" {
		t.Errorf("subscriber not masked to last four: %v", sub)
	}
	if out["invocation_id"] != "inv_1" || out["contract_version"] != pc.ContractVersion {
		t.Errorf("provenance missing: %v", out)
	}
}

// The wire never upgrades or invents a state: an empty or unrecognised one is
// UNKNOWN.
func TestSubscriberStateIsUnknownUnlessDefinite(t *testing.T) {
	for _, state := range []pc.ServiceState{"", "LIVE", pc.ServiceUnknown} {
		gw := &fakeProviderGateway{result: subscriberResult(state)}
		rec := postJSON(t, provHandler(gw).GetProvisioningSubscriber, "tenant-a", `{"subscriber":{"msisdn":"1"}}`)
		if !strings.Contains(rec.Body.String(), `"state":"UNKNOWN"`) {
			t.Errorf("state %q reached the wire as: %s", state, rec.Body.String())
		}
	}
}

func TestProvisioningErrorStatusMapping(t *testing.T) {
	cases := []struct {
		code pc.ErrorCode
		want int
	}{
		{pc.ErrCodeInvalidRequest, http.StatusBadRequest},
		{pc.ErrCodeDeclined, http.StatusUnprocessableEntity},
		{pc.ErrCodeNotFound, http.StatusNotFound},
		{pc.ErrCodeRateLimited, http.StatusTooManyRequests},
		{pc.ErrCodeUnsupported, http.StatusNotImplemented},
		{pc.ErrCodeProviderUnavailable, http.StatusBadGateway},
		{pc.ErrCodeUnmapped, http.StatusBadGateway},
		{pc.ErrCodeAuthentication, http.StatusBadGateway},
	}
	for _, tc := range cases {
		gw := &fakeProviderGateway{err: pc.NewError(tc.code, "x", "105", "subscriber is not valid")}
		rec := postJSON(t, provHandler(gw).GetProvisioningSubscriber, "tenant-a", `{"subscriber":{"msisdn":"1"}}`)
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.code, rec.Code, tc.want)
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env["code"] != string(tc.code) {
			t.Errorf("%s: envelope %s", tc.code, rec.Body.String())
		}
		if _, ok := env["retryable"]; !ok {
			t.Errorf("%s: envelope has no retryable flag", tc.code)
		}
	}
}

// Payments keep their existing mapping: a decline is still 402 there.
func TestPaymentDeclineMappingIsUnchanged(t *testing.T) {
	h := provHandler(nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/providers/payments/authorize", nil)
	h.writeCanonicalError(rec, req, "AuthorizePayment", pc.NewError(pc.ErrCodeDeclined, "declined", "", ""))
	if rec.Code != http.StatusPaymentRequired {
		t.Errorf("payment decline status %d, want 402", rec.Code)
	}
}

func TestDeviceLookupReturnsMaskedTriStateCapabilities(t *testing.T) {
	gw := &fakeProviderGateway{result: &providergatewayUC.Result{
		Response: &pc.DeviceInfo{IMEI: fullIMEI, TAC: "35693803", VoLTECapable: pc.CapableYes, ESIMCapable: ""},
		Provider: "nexus", ContractVersion: pc.ContractVersion, InvocationID: "inv_d",
	}}
	rec := postJSON(t, provHandler(gw).GetProvisioningDevice, "tenant-a", `{"imei":"`+fullIMEI+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, fullIMEI) || !strings.Contains(body, `"imei_last4":"3809"`) {
		t.Errorf("IMEI not masked: %s", body)
	}
	if !strings.Contains(body, `"volte_capable":"YES"`) || !strings.Contains(body, `"esim_capable":"UNKNOWN"`) {
		t.Errorf("capabilities not tri-state: %s", body)
	}
	if gw.gotDevice == nil || gw.gotDevice.IMEI != fullIMEI {
		t.Errorf("request not passed through: %+v", gw.gotDevice)
	}
}

func TestProvisioningLookupRejectsMalformedJSON(t *testing.T) {
	gw := &fakeProviderGateway{}
	rec := postJSON(t, provHandler(gw).GetProvisioningSubscriber, "tenant-a", `{not json`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", rec.Code)
	}
	if gw.gotSub != nil {
		t.Error("a malformed body reached the gateway")
	}
}

func TestProvisioningLookupWithoutGatewayIs503(t *testing.T) {
	rec := postJSON(t, provHandler(nil).GetProvisioningSubscriber, "tenant-a", `{"subscriber":{"msisdn":"1"}}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", rec.Code)
	}
}

// ZN-ADR-018 MapperTest: a DTO built from a fully populated domain response
// carries no full identifier.
func TestProvisioningMappersCarryNoFullIdentifier(t *testing.T) {
	sub, ok := mapper.MapSubscriberLookup(subscriberResult(pc.ServiceActive))
	if !ok {
		t.Fatal("mapper refused a subscriber result")
	}
	dev, ok := mapper.MapDeviceLookup(&providergatewayUC.Result{Response: &pc.DeviceInfo{IMEI: fullIMEI}})
	if !ok {
		t.Fatal("mapper refused a device result")
	}
	for name, v := range map[string]any{"subscriber": sub, "device": dev} {
		encoded, _ := json.Marshal(v)
		for _, denied := range []string{fullMSISDN, fullICCID, fullIMEI, `"msisdn"`, `"iccid"`, `"imei"`, "tenant_id", "connector_id"} {
			if strings.Contains(string(encoded), denied) {
				t.Errorf("%s DTO carries %s: %s", name, denied, encoded)
			}
		}
	}
	if _, ok := mapper.MapSubscriberLookup(&providergatewayUC.Result{Response: &pc.DeviceInfo{}}); ok {
		t.Error("a device result was mapped as a subscriber")
	}
}
