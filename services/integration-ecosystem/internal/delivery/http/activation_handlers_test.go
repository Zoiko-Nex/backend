package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// HTTP tests for the canonical SIM activation and its status read.

const activateBody = `{"subscriber":{"iccid":"` + fullICCID + `"},"plan_reference":"zm-unlimited",` +
	`"billing_reference":"zm-retail","postal_code":"98101"}`

func TestActivateSIMIsAcceptedNeverConfirmedAndTakesTheHeaderKey(t *testing.T) {
	// Even a gateway answer marked confirmed goes out as PENDING, unconfirmed.
	gw := &fakeProviderGateway{result: &providergatewayUC.Result{
		Response: &pc.ProvisioningResult{
			Subscriber: pc.SubscriberRef{ICCID: fullICCID}, State: pc.ServiceActive, Confirmed: true,
			AllocatedMSISDN: fullMSISDN, ProviderReference: "ZNABCDEFGHJKMNPQRSTVWX",
		},
		Provider: "nexus", InvocationID: "inv_1",
	}}
	req := activationRequest(t, gw.ActivateSIMHandler(), "tenant-a", activateBody, "key-1")
	if req.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", req.Code, req.Body)
	}
	body := req.Body.String()
	for _, leaked := range []string{fullICCID, fullMSISDN} {
		if strings.Contains(body, leaked) {
			t.Fatalf("activation answer carries a full identifier: %s", body)
		}
	}
	var out struct {
		Response struct {
			State     string `json:"state"`
			Confirmed bool   `json:"confirmed"`
		} `json:"response"`
	}
	if err := json.Unmarshal(req.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Response.Confirmed || out.Response.State != string(pc.ServicePending) {
		t.Fatalf("activation answer = %+v, want PENDING and unconfirmed", out.Response)
	}
	if gw.gotActivate == nil || gw.gotActivate.IdempotencyKey != "key-1" {
		t.Fatalf("Idempotency-Key header not carried to the gateway: %+v", gw.gotActivate)
	}
	if gw.gotTenant != "tenant-a" {
		t.Fatalf("tenant = %q", gw.gotTenant)
	}
}

func TestChangeLineIsAcceptedNeverConfirmedAndTakesTheHeaderKey(t *testing.T) {
	gw := &fakeProviderGateway{result: &providergatewayUC.Result{Response: &pc.ProvisioningResult{
		Subscriber: pc.SubscriberRef{ICCID: fullICCID}, State: pc.ServiceSuspended, Confirmed: true}}}
	rec := activationRequest(t, provHandler(gw).ChangeLine, "tenant-a",
		`{"change":"SUSPEND","subscriber":{"msisdn":"`+fullMSISDN+`","iccid":"`+fullICCID+`"},"reason":"lost phone"}`, "key-1")
	if rec.Code != http.StatusAccepted || strings.Contains(rec.Body.String(), fullICCID) || !strings.Contains(rec.Body.String(), `"confirmed":false`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if gw.gotChange.IdempotencyKey != "key-1" || gw.gotChange.Change != pc.LineSuspend || gw.gotTenant != "tenant-a" {
		t.Fatalf("%+v", gw.gotChange)
	}
	gw = &fakeProviderGateway{err: pc.NewError(pc.ErrCodeDeclined, "nothing was sent", "", "")}
	if rec := activationRequest(t, provHandler(gw).ChangeLine, "tenant-a", `{}`, "key-1"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a locked line: %d", rec.Code)
	}
}

func TestActivateSIMErrorMapping(t *testing.T) {
	cases := []struct {
		code pc.ErrorCode
		want int
	}{
		{pc.ErrCodeInvalidRequest, http.StatusBadRequest},
		{pc.ErrCodeDeclined, http.StatusUnprocessableEntity},
		{pc.ErrCodeOutcomeUnknown, http.StatusConflict},
		{pc.ErrCodeUnsupported, http.StatusNotImplemented},
		{pc.ErrCodeProviderUnavailable, http.StatusBadGateway},
	}
	for _, c := range cases {
		gw := &fakeProviderGateway{err: pc.NewError(c.code, "x", "", "")}
		rec := activationRequest(t, gw.ActivateSIMHandler(), "tenant-a", activateBody, "key-1")
		if rec.Code != c.want {
			t.Errorf("%s: status = %d, want %d", c.code, rec.Code, c.want)
		}
	}
}

func TestActivationStatusCarriesTheNumberOnlyWhenConfirmed(t *testing.T) {
	for _, st := range []pc.ActivationStatusCode{pc.ActivationPending, pc.ActivationOutcomeUnknown,
		pc.ActivationRejected, pc.ActivationNotSent, pc.ActivationInProgress} {
		gw := &fakeProviderGateway{status: &pc.ActivationStatus{Status: st, MSISDN: fullMSISDN, ConfirmedBy: pc.ConfirmedByCallback}}
		rec := activationRequest(t, gw.StatusHandler(), "tenant-a",
			`{"idempotency_key":"key-1","subscriber":{"iccid":"`+fullICCID+`"}}`, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", st, rec.Code)
		}
		if strings.Contains(rec.Body.String(), fullMSISDN) || strings.Contains(rec.Body.String(), "confirmed_by") {
			t.Errorf("%s: an unconfirmed status carries the number or a confirmation: %s", st, rec.Body)
		}
	}

	gw := &fakeProviderGateway{status: &pc.ActivationStatus{Status: pc.ActivationConfirmed,
		ConfirmedBy: pc.ConfirmedBySubscriberLookup, MSISDN: fullMSISDN}}
	rec := activationRequest(t, gw.StatusHandler(), "tenant-b",
		`{"idempotency_key":"key-1","subscriber":{"iccid":"`+fullICCID+`"}}`, "")
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["status"] != "CONFIRMED" || out["msisdn"] != fullMSISDN || out["confirmed_by"] != pc.ConfirmedBySubscriberLookup {
		t.Fatalf("confirmed status = %v", out)
	}
	if strings.Contains(rec.Body.String(), fullICCID) {
		t.Fatalf("status echoes the ICCID: %s", rec.Body)
	}
	if gw.gotTenant != "tenant-b" || gw.gotStatus.IdempotencyKey != "key-1" {
		t.Fatalf("tenant/key not carried: %q %+v", gw.gotTenant, gw.gotStatus)
	}
}

func TestActivationRoutesWithoutGatewayAre503(t *testing.T) {
	h := provHandler(nil)
	h.providerGateway = nil
	for _, fn := range []http.HandlerFunc{h.ActivateSIM, h.GetSIMActivationStatus, h.ChangeLine, h.GetLineChangeStatus} {
		if rec := postJSON(t, fn, "tenant-a", activateBody); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want 503", rec.Code)
		}
	}
}

// helpers

func (f *fakeProviderGateway) ActivateSIMHandler() http.HandlerFunc {
	return provHandler(f).ActivateSIM
}

func (f *fakeProviderGateway) StatusHandler() http.HandlerFunc {
	return provHandler(f).GetSIMActivationStatus
}

func activationRequest(t *testing.T, h http.HandlerFunc, tenant, body, key string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/providers/provisioning/sims/activate", strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req = req.WithContext(context.WithValue(req.Context(), postgres.TenantIDKey, tenant))
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}
