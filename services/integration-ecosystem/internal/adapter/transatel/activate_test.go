package transatel

import (
	"context"
	"encoding/json"
	"testing"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Activation translation tests, on bodies in the shape of the public spec's
// ActivateRequestWithServiceProfile and ProvisioningResponse.

func activateReq() *pc.SIMActivateRequest {
	return &pc.SIMActivateRequest{
		Subscriber:     pc.SubscriberRef{ICCID: " 8944000000000000001 "},
		PlanReference:  "zm-uk-10gb",
		IdempotencyKey: "prov-123-attempt-1",
	}
}

func TestBuildActivate(t *testing.T) {
	call, err := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, activateReq())
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opSIMActivateByICCID || call.PathParams["iccid"] != "8944000000000000001" {
		t.Errorf("got %s %v", call.OperationName, call.PathParams)
	}
	if call.IdempotencyKey != "prov-123-attempt-1" || call.ContentType != "application/json" {
		t.Errorf("idempotency/content-type = %q/%q", call.IdempotencyKey, call.ContentType)
	}
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		t.Fatal(err)
	}
	// Every SIM is activated on the activation profile; the bundle comes after.
	want := map[string]any{"serviceProfile": "Commercial Zoiko", "ratePlan": "MVNA Wholesale PAYM 7", "externalReference": "prov-123-attempt-1"}
	if len(body) != len(want) {
		t.Errorf("body carries unexpected fields: %v", body)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
}

// The rate plan is optional in the service-profile variant: without the
// setting it is left out, never guessed.
func TestBuildActivateWithoutRatePlanSetting(t *testing.T) {
	noRate := fakeMappings{"conn-uk": {dommap.KindPlan: {"Zoiko 10GB": "zm-uk-10gb"},
		dommap.KindBillingCode: {"Commercial Zoiko": "transatel.activation_profile"}}}
	call, err := New(noRate).ForConnector("conn-uk").Build(context.Background(), pc.OpSIMActivate, activateReq())
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(call.Body, &body)
	if _, ok := body["ratePlan"]; ok || body["serviceProfile"] != "Commercial Zoiko" {
		t.Errorf("body = %v", body)
	}
}

// Without the activation profile setting nothing is sent: a SIM activated on a
// guessed profile is on the wrong account configuration.
func TestBuildActivateNeedsTheActivationProfile(t *testing.T) {
	noProfile := fakeMappings{"conn-uk": {dommap.KindPlan: {"Zoiko 10GB": "zm-uk-10gb"}}}
	_, err := New(noProfile).ForConnector("conn-uk").Build(context.Background(), pc.OpSIMActivate, activateReq())
	if e := pcErr(t, err); e.Code != pc.ErrCodeInvalidRequest {
		t.Errorf("code = %s", e.Code)
	}
}

func TestBuildActivateRefusesReservedProductName(t *testing.T) {
	req := activateReq()
	req.PlanReference = "transatel.rate_plan"
	_, err := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, req)
	if e := pcErr(t, err); e.Code != pc.ErrCodeInvalidRequest {
		t.Errorf("a product named like a setting must be refused, got %s", e.Code)
	}
}

func TestBuildActivateRefuses(t *testing.T) {
	cases := map[string]struct {
		adapter pc.Adapter
		mutate  func(*pc.SIMActivateRequest)
	}{
		"no ICCID":                {bound("conn-uk"), func(r *pc.SIMActivateRequest) { r.Subscriber = pc.SubscriberRef{MSISDN: "447700900001"} }},
		"unmapped product":        {bound("conn-uk"), func(r *pc.SIMActivateRequest) { r.PlanReference = "zm-uk-unlimited" }},
		"other connector's plans": {bound("conn-other"), func(*pc.SIMActivateRequest) {}},
		"no mapping registry":     {New(nil).ForConnector("conn-uk"), func(*pc.SIMActivateRequest) {}},
		"no idempotency key":      {bound("conn-uk"), func(r *pc.SIMActivateRequest) { r.IdempotencyKey = " " }},
		"no plan":                 {bound("conn-uk"), func(r *pc.SIMActivateRequest) { r.PlanReference = "" }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := activateReq()
			tc.mutate(req)
			_, err := tc.adapter.Build(context.Background(), pc.OpSIMActivate, req)
			if e := pcErr(t, err); e.Code != pc.ErrCodeInvalidRequest {
				t.Errorf("code = %s, want INVALID_REQUEST", e.Code)
			}
		})
	}
}

func TestBuildActivateWrongType(t *testing.T) {
	_, err := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, &pc.SubscriberGetRequest{})
	if e := pcErr(t, err); e.Code != pc.ErrCodeInvalidRequest {
		t.Errorf("code = %s", e.Code)
	}
}

func TestParseActivateAcceptedIsPending(t *testing.T) {
	// SUCCESS is the synchronous step only, so it is not confirmation either.
	for _, ts := range []string{"PENDING", "SUCCESS"} {
		out, err := bound("conn-uk").Parse(context.Background(), pc.OpSIMActivate, 201,
			[]byte(`{"transactionId":"tx-42","simSerial":"8944000000000000001","transactionStatus":"`+ts+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		r := out.(*pc.ProvisioningResult)
		if r.State != pc.ServicePending || r.Confirmed {
			t.Errorf("%s: an accepted activation is PENDING and unconfirmed, got %s confirmed=%v", ts, r.State, r.Confirmed)
		}
		if r.ProviderReference != "tx-42" || r.Subscriber.ICCID != "8944000000000000001" {
			t.Errorf("%s: ref/iccid = %q/%q", ts, r.ProviderReference, r.Subscriber.ICCID)
		}
	}
}

func TestParseActivateEmptyAccepted(t *testing.T) {
	out, err := bound("conn-uk").Parse(context.Background(), pc.OpSIMActivate, 202, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := out.(*pc.ProvisioningResult); r.State != pc.ServicePending || r.Confirmed {
		t.Errorf("got %+v", r)
	}
}

func TestParseActivateErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   pc.ErrorCode
	}{
		{"2xx unreadable", 200, `<html>ok</html>`, pc.ErrCodeOutcomeUnknown},
		{"auth", 401, ``, pc.ErrCodeAuthentication},
		{"forbidden", 403, ``, pc.ErrCodeAuthentication},
		{"throttled", 429, ``, pc.ErrCodeRateLimited},
		{"unknown SIM", 400, `{"title":"SUBSCRIBER_NOT_FOUND","detail":"Subscriber is unknown"}`, pc.ErrCodeNotFound},
		{"404 is a wrong path", 404, `{"title":"NOT_FOUND","detail":"URL does not map any operation"}`, pc.ErrCodeUnmapped},
		{"bare 404", 404, ``, pc.ErrCodeUnmapped},
		{"wrong media type", 415, ``, pc.ErrCodeUnmapped},
		{"not for this account", 501, `{"title":"NOT_IMPLEMENTED"}`, pc.ErrCodeUnsupported},
		{"already active", 400, `{"title":"BAD_REQUEST","detail":"SIM is not dedicated to activation"}`, pc.ErrCodeDeclined},
		{"pending on SIM", 409, `{"title":"CONFLICT","detail":"Another request is still pending on this SIM card"}`, pc.ErrCodeDeclined},
		{"unprocessable", 422, `{}`, pc.ErrCodeDeclined},
		{"server error", 500, ``, pc.ErrCodeOutcomeUnknown},
		{"gateway timeout", 504, ``, pc.ErrCodeOutcomeUnknown},
		{"request timeout", 408, ``, pc.ErrCodeOutcomeUnknown},
		{"unclassified 4xx", 418, ``, pc.ErrCodeOutcomeUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bound("conn-uk").Parse(context.Background(), pc.OpSIMActivate, tc.status, []byte(tc.body))
			if e := pcErr(t, err); e.Code != tc.want {
				t.Errorf("HTTP %d → %s, want %s", tc.status, e.Code, tc.want)
			}
		})
	}
}

func TestParseActivateCarriesProviderDetail(t *testing.T) {
	_, err := bound("conn-uk").Parse(context.Background(), pc.OpSIMActivate, 400,
		[]byte(`{"title":"BAD_REQUEST","detail":"SIM is not dedicated to activation"}`))
	e := pcErr(t, err)
	if e.ProviderCode != "BAD_REQUEST" || e.ProviderMessage != "SIM is not dedicated to activation" {
		t.Errorf("provider message = %q; the detail field is what operators need to see", e.ProviderMessage)
	}
}
