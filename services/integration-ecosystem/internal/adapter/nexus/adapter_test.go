package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// stubPlans is a registered-mapping stand-in. The real one reads
// integration_mapping_versions; what matters for these tests is that an unmapped
// reference fails rather than defaulting.
type stubPlans struct {
	toProvider  map[string]string
	toCanonical map[string]string
	features    map[string]string
}

func plans() *stubPlans {
	return &stubPlans{
		toProvider:  map[string]string{"prod_unlimited": "TMO_UNL_50"},
		toCanonical: map[string]string{"TMO_UNL_50": "prod_unlimited"},
		features:    map[string]string{"WFCM": "feature_wifi_calling", "TETH": "feature_tethering"},
	}
}

func (s *stubPlans) ToProviderPlan(_ context.Context, ref string) (string, error) {
	return s.toProvider[ref], nil
}
func (s *stubPlans) ToCanonicalPlan(_ context.Context, code string) (string, error) {
	return s.toCanonical[code], nil
}
func (s *stubPlans) ToCanonicalFeatures(_ context.Context, codes []string) ([]string, error) {
	var out []string
	for _, c := range codes {
		if mapped, ok := s.features[c]; ok {
			out = append(out, mapped)
		}
	}
	return out, nil
}

func ref() pc.SubscriberRef {
	return pc.SubscriberRef{MSISDN: "12065550100", ICCID: "8901260123456789012"}
}

func decodeBody(t *testing.T, call *pc.ProviderCall) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(call.Body, &out); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	return out
}

// ─── the ACL boundary ────────────────────────────────────────────────────────

// TestCanonicalContractCarriesNoProviderVocabulary is the property the whole
// adapter exists to hold. A SOC is a T-Mobile service-ordering code; if one
// reaches a canonical response, order-management is coupled to T-Mobile.
func TestCanonicalContractCarriesNoProviderVocabulary(t *testing.T) {
	a := New(plans())
	body := []byte(`{
		"msisdn":"12065550100",
		"status":"ACTIVE",
		"data":{"planCode":"TMO_UNL_50","socs":"WFCM,TETH,UNKNOWN_SOC","subscriberId":"NX-99"}
	}`)

	parsed, err := a.Parse(context.Background(), pc.OpSubscriberGet, 200, body)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	resp := parsed.(*pc.SubscriberGetResponse)

	encoded, _ := json.Marshal(resp)
	wire := string(encoded)
	for _, leak := range []string{"TMO_UNL_50", "WFCM", "TETH", "UNKNOWN_SOC", "socs", "planCode"} {
		if strings.Contains(wire, leak) {
			t.Errorf("provider vocabulary %q reached the canonical response: %s", leak, wire)
		}
	}

	if resp.PlanReference != "prod_unlimited" {
		t.Errorf("plan not mapped to canonical: %q", resp.PlanReference)
	}
	// The unmapped SOC is dropped, not passed through.
	if len(resp.Features) != 2 {
		t.Errorf("want 2 mapped features, got %v", resp.Features)
	}
}

// TestUnmappedPlanIsRefusedNotDefaulted: activating on whatever the provider
// treats as a default plan bills a customer for something nobody chose.
func TestUnmappedPlanIsRefusedNotDefaulted(t *testing.T) {
	a := New(plans())
	_, err := a.Build(context.Background(), pc.OpSIMActivate, &pc.SIMActivateRequest{
		Subscriber:     ref(),
		PlanReference:  "prod_nobody_mapped",
		IdempotencyKey: "idem-1",
	})
	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeInvalidRequest {
		t.Fatalf("want INVALID_REQUEST for an unmapped product, got %v", err)
	}
}

func TestActivateWithoutAPlanMapperIsRefused(t *testing.T) {
	a := New(nil)
	_, err := a.Build(context.Background(), pc.OpSIMActivate, &pc.SIMActivateRequest{
		Subscriber:     ref(),
		PlanReference:  "prod_unlimited",
		IdempotencyKey: "idem-1",
	})
	if err == nil {
		t.Fatal("an activation proceeded with no registered plan mapping (INT-ARC-012)")
	}
}

// ─── idempotency at the contract boundary ────────────────────────────────────

// TestWritesRequireAnIdempotencyKey is INT-API-009 enforced where a caller
// cannot skip it.
func TestWritesRequireAnIdempotencyKey(t *testing.T) {
	a := New(plans())

	if _, err := a.Build(context.Background(), pc.OpSIMActivate, &pc.SIMActivateRequest{
		Subscriber:    ref(),
		PlanReference: "prod_unlimited",
	}); err == nil {
		t.Error("an activation was built with no idempotency key")
	}

	for _, op := range []pc.Operation{pc.OpSubscriberSuspend, pc.OpSubscriberRestore} {
		if _, err := a.Build(context.Background(), op, &pc.ServiceChangeRequest{
			Subscriber: ref(),
			Reason:     "non-payment",
		}); err == nil {
			t.Errorf("%s was built with no idempotency key", op)
		}
	}
}

func TestReadsDoNotRequireAnIdempotencyKey(t *testing.T) {
	a := New(plans())
	if _, err := a.Build(context.Background(), pc.OpSubscriberGet,
		&pc.SubscriberGetRequest{Subscriber: ref()}); err != nil {
		t.Fatalf("a read required an idempotency key: %v", err)
	}
}

func TestIdempotencyKeyTravelsAsPartnerTransactionID(t *testing.T) {
	a := New(plans())
	call, err := a.Build(context.Background(), pc.OpSubscriberSuspend, &pc.ServiceChangeRequest{
		Subscriber:     ref(),
		Reason:         "non-payment",
		IdempotencyKey: "idem-abc",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if call.IdempotencyKey != "idem-abc" {
		t.Errorf("key not carried on the call: %q", call.IdempotencyKey)
	}
	if got := decodeBody(t, call)["partnerTransactionId"]; got != "idem-abc" {
		t.Errorf("partnerTransactionId = %v", got)
	}
}

// TestSuspensionReasonStaysInternal — evidence about why we acted, with no
// purpose in a partner's system (INT-DPR-002).
func TestSuspensionReasonStaysInternal(t *testing.T) {
	a := New(plans())
	call, _ := a.Build(context.Background(), pc.OpSubscriberSuspend, &pc.ServiceChangeRequest{
		Subscriber:     ref(),
		Reason:         "non-payment after three dunning attempts",
		IdempotencyKey: "idem-1",
	})
	if strings.Contains(string(call.Body), "dunning") {
		t.Fatalf("the internal reason was sent to the provider: %s", call.Body)
	}
}

func TestServiceChangeRequiresAReason(t *testing.T) {
	a := New(plans())
	_, err := a.Build(context.Background(), pc.OpSubscriberSuspend, &pc.ServiceChangeRequest{
		Subscriber:     ref(),
		IdempotencyKey: "idem-1",
	})
	if err == nil {
		t.Fatal("a suspension with no recorded reason was permitted")
	}
}

func TestSubscriberReferenceRequiresAnIdentifier(t *testing.T) {
	a := New(plans())
	_, err := a.Build(context.Background(), pc.OpSubscriberGet,
		&pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{SubscriberID: "sub_1"}})
	if err == nil {
		t.Fatal("a request with only a ZoikoNex id was built; the provider has never heard of it")
	}
}

// ─── HTTP 200 is not success ─────────────────────────────────────────────────

// TestBusinessFailureOnHTTP200IsNotSuccess is the trap this integration is most
// likely to fall into. Nexus answered "105 — subscriber is not valid" with a 200
// during testing.
func TestBusinessFailureOnHTTP200IsNotSuccess(t *testing.T) {
	a := New(plans())
	body := []byte(`{"resultCode":"105","message":"subscriber is not valid"}`)

	_, err := a.Parse(context.Background(), pc.OpSubscriberGet, 200, body)
	if err == nil {
		t.Fatal("a 200 carrying result code 105 was treated as success")
	}

	var canonical *pc.Error
	if !errors.As(err, &canonical) {
		t.Fatalf("want a canonical error, got %T", err)
	}
	if canonical.Code != pc.ErrCodeDeclined {
		t.Errorf("want DECLINED, got %s", canonical.Code)
	}
	if canonical.Retryable {
		t.Error("a deterministic business rejection was marked retryable (INT-API-017)")
	}
	if canonical.ProviderCode != "105" {
		t.Errorf("provider code not carried for support: %q", canonical.ProviderCode)
	}
}

// TestUnknownResultCodeOnAReadIsUnmapped: an unverified code is a visible
// adapter gap, not a default.
func TestUnknownResultCodeOnAReadIsUnmapped(t *testing.T) {
	a := New(plans())
	_, err := a.Parse(context.Background(), pc.OpSubscriberGet, 200,
		[]byte(`{"resultCode":"777","message":"something we have never seen"}`))

	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeUnmapped {
		t.Fatalf("want UNMAPPED_PROVIDER_ERROR, got %v", err)
	}
	if canonical.Retryable {
		t.Error("an unclassifiable answer was marked retryable")
	}
}

// TestUnknownResultCodeOnAWriteIsOutcomeUnknown is the INT-API-016 case, and the
// reason the read and write paths must differ. We do not know whether a
// subscriber's service just changed, so a retry is the one thing that must not
// happen automatically.
func TestUnknownResultCodeOnAWriteIsOutcomeUnknown(t *testing.T) {
	a := New(plans())
	for _, op := range []pc.Operation{pc.OpSIMActivate, pc.OpSubscriberSuspend, pc.OpSubscriberRestore} {
		_, err := a.Parse(context.Background(), op, 200, []byte(`{"resultCode":"777"}`))

		var canonical *pc.Error
		if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeOutcomeUnknown {
			t.Errorf("%s: want OUTCOME_UNKNOWN, got %v", op, err)
			continue
		}
		if canonical.Retryable {
			t.Errorf("%s: an unknown outcome was marked retryable", op)
		}
		if !strings.Contains(canonical.Message, "query provider state") {
			t.Errorf("%s: the message does not say what to do instead: %s", op, canonical.Message)
		}
	}
}

// TestServerErrorOnAWriteIsOutcomeUnknownNotUnavailable: a 5xx on a write means
// the request was transmitted and may have been applied before the provider
// failed to answer. Reporting "unavailable" invites a retry, and a retried
// activation allocates a second number.
func TestServerErrorOnAWriteIsOutcomeUnknownNotUnavailable(t *testing.T) {
	a := New(plans())

	_, err := a.Parse(context.Background(), pc.OpSIMActivate, 503, []byte(`{}`))
	var write *pc.Error
	if !errors.As(err, &write) || write.Code != pc.ErrCodeOutcomeUnknown {
		t.Fatalf("write: want OUTCOME_UNKNOWN on 503, got %v", err)
	}
	if write.Retryable {
		t.Error("write: an unknown outcome was marked retryable")
	}

	// A read has no effect, so a 5xx there is simply unavailable and retryable.
	_, err = a.Parse(context.Background(), pc.OpSubscriberGet, 503, []byte(`{}`))
	var read *pc.Error
	if !errors.As(err, &read) || read.Code != pc.ErrCodeProviderUnavailable {
		t.Fatalf("read: want PROVIDER_UNAVAILABLE on 503, got %v", err)
	}
	if !read.Retryable {
		t.Error("read: a provider outage on a side-effect-free call should retry")
	}
}

func TestStatusCodeClassification(t *testing.T) {
	a := New(plans())
	cases := []struct {
		status    int
		want      pc.ErrorCode
		retryable bool
	}{
		{401, pc.ErrCodeAuthentication, false},
		{403, pc.ErrCodeAuthentication, false},
		{404, pc.ErrCodeNotFound, false},
		{429, pc.ErrCodeRateLimited, true},
		{400, pc.ErrCodeDeclined, false},
	}
	for _, tc := range cases {
		_, err := a.Parse(context.Background(), pc.OpSubscriberGet, tc.status, []byte(`{}`))
		var canonical *pc.Error
		if !errors.As(err, &canonical) || canonical.Code != tc.want {
			t.Errorf("HTTP %d: want %s, got %v", tc.status, tc.want, err)
			continue
		}
		if canonical.Retryable != tc.retryable {
			t.Errorf("HTTP %d: retryable = %v, want %v", tc.status, canonical.Retryable, tc.retryable)
		}
	}
}

// TestUndecodableBodyOnAWriteIsOutcomeUnknown: garbage back from a write is not
// evidence the write failed.
func TestUndecodableBodyOnAWriteIsOutcomeUnknown(t *testing.T) {
	a := New(plans())
	_, err := a.Parse(context.Background(), pc.OpSIMActivate, 200, []byte(`<html>gateway error</html>`))

	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeOutcomeUnknown {
		t.Fatalf("want OUTCOME_UNKNOWN, got %v", err)
	}
}

// ─── state mapping ───────────────────────────────────────────────────────────

// TestUnrecognisedStatusIsNeverActive. A wrong ACTIVE is unbilled service or a
// billed customer with no signal.
func TestUnrecognisedStatusIsNeverActive(t *testing.T) {
	a := New(plans())
	for _, status := range []string{"WEIRD_NEW_STATE", "", "ACTIVE_PENDING_SOMETHING", "0"} {
		body := []byte(`{"msisdn":"12065550100","status":"` + status + `"}`)
		parsed, err := a.Parse(context.Background(), pc.OpSubscriberGet, 200, body)
		if err != nil {
			t.Fatalf("status %q: unexpected error %v", status, err)
		}
		if got := parsed.(*pc.SubscriberGetResponse).State; got == pc.ServiceActive {
			t.Errorf("status %q was mapped to ACTIVE", status)
		}
	}
}

func TestServiceStateMapping(t *testing.T) {
	a := New(plans())
	cases := map[string]pc.ServiceState{
		"ACTIVE":      pc.ServiceActive,
		"active":      pc.ServiceActive,
		"SUSPENDED":   pc.ServiceSuspended,
		"TERMINATED":  pc.ServiceDeactivated,
		"IN_PROGRESS": pc.ServicePending,
		"nonsense":    pc.ServiceUnknown,
	}
	for status, want := range cases {
		body := []byte(`{"status":"` + status + `","msisdn":"1"}`)
		parsed, _ := a.Parse(context.Background(), pc.OpSubscriberGet, 200, body)
		if got := parsed.(*pc.SubscriberGetResponse).State; got != want {
			t.Errorf("%q: want %s, got %s", status, want, got)
		}
	}
}

// TestWriteWithAnUnreadableStateIsNotConfirmed: asserting the requested outcome
// would be claiming something the provider never said, and billing reads this
// field.
func TestWriteWithAnUnreadableStateIsNotConfirmed(t *testing.T) {
	a := New(plans())
	parsed, err := a.Parse(context.Background(), pc.OpSubscriberSuspend, 200,
		[]byte(`{"msisdn":"12065550100"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := parsed.(*pc.ProvisioningResult)

	if result.Confirmed {
		t.Error("an effect was reported confirmed without the provider reporting a state")
	}
	if result.State != pc.ServicePending {
		t.Errorf("want PENDING, got %s", result.State)
	}
	if result.State == pc.ServiceSuspended {
		t.Error("the requested outcome was echoed back as fact")
	}
}

func TestConfirmedWriteReportsTheProviderState(t *testing.T) {
	a := New(plans())
	parsed, err := a.Parse(context.Background(), pc.OpSIMActivate, 200,
		[]byte(`{"status":"ACTIVE","msisdn":"12065550199","data":{"allocatedMsisdn":"12065550199"}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := parsed.(*pc.ProvisioningResult)

	if !result.Confirmed || result.State != pc.ServiceActive {
		t.Fatalf("want a confirmed ACTIVE, got confirmed=%v state=%s", result.Confirmed, result.State)
	}
	if result.AllocatedMSISDN != "12065550199" {
		t.Errorf("allocated number not surfaced: %q", result.AllocatedMSISDN)
	}
}

// ─── device capability ───────────────────────────────────────────────────────

// TestDeviceCapabilitiesAreTriState: "the provider did not say" and "the
// provider said no" lead to different product decisions.
func TestDeviceCapabilitiesAreTriState(t *testing.T) {
	a := New(plans())
	parsed, err := a.Parse(context.Background(), pc.OpDeviceGet, 200, []byte(`{
		"imei":"356938035643809","volteCapable":true,"wfcCapable":false
	}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	info := parsed.(*pc.DeviceInfo)

	if info.VoLTECapable != pc.CapableYes {
		t.Errorf("volte: want YES, got %s", info.VoLTECapable)
	}
	if info.WiFiCallingCapable != pc.CapableNo {
		t.Errorf("wfc: want NO, got %s", info.WiFiCallingCapable)
	}
	// Absent, not false.
	if info.ESIMCapable != pc.CapableUnknown {
		t.Errorf("esim: want UNKNOWN for an absent field, got %s", info.ESIMCapable)
	}
	if info.FiveGCapable != pc.CapableUnknown {
		t.Errorf("5g: want UNKNOWN, got %s", info.FiveGCapable)
	}
}

func TestDeviceRequestNeedsAnIMEIOrTAC(t *testing.T) {
	a := New(plans())
	if _, err := a.Build(context.Background(), pc.OpDeviceGet, &pc.DeviceGetRequest{}); err == nil {
		t.Fatal("a device lookup with neither IMEI nor TAC was built")
	}
}

// ─── adapter plumbing ────────────────────────────────────────────────────────

func TestUnsupportedOperationIsRefused(t *testing.T) {
	a := New(plans())
	if _, err := a.Build(context.Background(), pc.OpPaymentAuthorize, &pc.SubscriberGetRequest{}); err == nil {
		t.Fatal("the provisioning adapter accepted a payment operation")
	}
}

func TestWrongCanonicalTypeIsDiagnosable(t *testing.T) {
	a := New(plans())
	_, err := a.Build(context.Background(), pc.OpSubscriberGet, &pc.DeviceGetRequest{IMEI: "1"})
	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeInvalidRequest {
		t.Fatalf("want INVALID_REQUEST, got %v", err)
	}
}

func TestOperationsRouteToTheProvisioningCapability(t *testing.T) {
	a := New(plans())
	for _, op := range a.Operations() {
		if !pc.IsProvisioning(op) {
			t.Errorf("%s is not part of the provisioning contract", op)
		}
		capability, err := pc.CapabilityOf(op)
		if err != nil {
			t.Errorf("%s: %v", op, err)
			continue
		}
		if capability != pc.CapabilityProvisioning {
			t.Errorf("%s routes to %s", op, capability)
		}
	}
}

// TestAdapterRegistersAlongsideTheOthers: capability plus provider is the lookup
// key, so a second MVNE is a registry entry rather than an API change.
func TestAdapterRegistersAlongsideTheOthers(t *testing.T) {
	registry := pc.NewRegistry()
	if err := registry.Register(New(plans())); err != nil {
		t.Fatalf("registration failed: %v", err)
	}
	found, err := registry.Lookup(pc.CapabilityProvisioning, "nexus")
	if err != nil {
		t.Fatalf("lookup failed: %v", err)
	}
	if found.APIVersion() != apiVersion {
		t.Errorf("api version not pinned: %q", found.APIVersion())
	}
	if !pc.Supports(found, pc.OpSIMActivate) {
		t.Error("registry reports the adapter does not support activation")
	}
}

// TestVerifiedTaxonomyIsHonestAboutItsSize. One code has been verified. The
// table must not quietly grow by invention — G1 closes it from the provider's
// own /result_code/all_result_code_examples.
func TestVerifiedTaxonomyIsHonestAboutItsSize(t *testing.T) {
	known := KnownResultCodes()
	if len(known) == 0 {
		t.Fatal("no verified result codes at all")
	}
	if _, ok := known["105"]; !ok {
		t.Error("105, the one code actually observed, is missing")
	}
}
