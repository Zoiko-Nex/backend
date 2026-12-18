package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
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
func (s *stubPlans) ToProviderBillingCode(_ context.Context, ref string) (string, error) {
	if ref == "billing_standard" {
		return "83000001", nil
	}
	return "", nil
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

// TestActivateSendsTheFieldsNexusRequires pins the body to ActivateSubscriberDto,
// the shape the live API accepted on 2026-12-15.
func TestActivateSendsTheFieldsNexusRequires(t *testing.T) {
	valid := func() *pc.SIMActivateRequest {
		return &pc.SIMActivateRequest{Subscriber: ref(), PlanReference: "prod_unlimited",
			BillingReference: "billing_standard", PostalCode: "10001", IdempotencyKey: "idem-1"}
	}
	call, err := New(plans()).Build(context.Background(), pc.OpSIMActivate, valid())
	if err != nil {
		t.Fatal(err)
	}
	body := decodeBody(t, call)
	for field, want := range map[string]string{
		"iccid": "8901260123456789012", "planId": "TMO_UNL_50", "billingCode": "83000001", "zip": "10001",
	} {
		if body[field] != want {
			t.Errorf("%s = %v, want %q", field, body[field], want)
		}
	}
	for _, field := range []string{"planCode", "zipCode", "msisdn", "e911Address"} {
		if _, ok := body[field]; ok {
			t.Errorf("%s is not a field of the Nexus activation request", field)
		}
	}

	withAddress := valid()
	withAddress.EmergencyAddress = &pc.EmergencyAddress{Street1: "101 Main St", Street2: "Ste 2", City: "Bellevue", State: "WA", PostalCode: "98006"}
	call, err = New(plans()).Build(context.Background(), pc.OpSIMActivate, withAddress)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := decodeBody(t, call)["e911Address"].(map[string]any)
	for field, want := range map[string]string{"street1": "101 Main St", "street2": "Ste 2", "city": "Bellevue", "state": "WA", "zip": "98006"} {
		if got[field] != want {
			t.Errorf("e911Address.%s = %v, want %q", field, got[field], want)
		}
	}

	for name, breakIt := range map[string]func(*pc.SIMActivateRequest){
		"partial emergency address": func(r *pc.SIMActivateRequest) {
			r.EmergencyAddress = &pc.EmergencyAddress{Street1: "101 Main St", City: "Bellevue", State: "WA"}
		},
		"no iccid":              func(r *pc.SIMActivateRequest) { r.Subscriber.ICCID = "" },
		"no postal code":        func(r *pc.SIMActivateRequest) { r.PostalCode = "" },
		"no billing reference":  func(r *pc.SIMActivateRequest) { r.BillingReference = "" },
		"unmapped billing code": func(r *pc.SIMActivateRequest) { r.BillingReference = "nobody_mapped" },
	} {
		r := valid()
		breakIt(r)
		var canonical *pc.Error
		if _, err := New(plans()).Build(context.Background(), pc.OpSIMActivate, r); !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeInvalidRequest {
			t.Errorf("%s: want INVALID_REQUEST, got %v", name, err)
		}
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

// The idempotency key stays on the call, where the gateway claims it, and is
// never sent as partnerTransactionId: every replay repeats the key, while the
// transaction id must name one request (the gateway stamps it).
func TestIdempotencyKeyIsNotSentAsPartnerTransactionID(t *testing.T) {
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
	if got, ok := decodeBody(t, call)["partnerTransactionId"]; ok {
		t.Errorf("the idempotency key reached the body as partnerTransactionId: %v", got)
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

// ─── the registry is the only classifier ─────────────────────────────────────
//
// Every answer below is classified the way production classifies it: by the
// real Interpreter, against a registry loaded from the checked-in reference file
// operators import (reference-data/nexus/result-codes.json). The adapter then
// reads that classification. Nothing in this package decides what a code means.

// refCodes is a resultcode.Repository over the reference file.
type refCodes struct{ byCode map[string][]resultcode.Entry }

func (r refCodes) List(context.Context, string) ([]resultcode.Entry, error) { return nil, nil }
func (r refCodes) ForCode(_ context.Context, _ string, code string) ([]resultcode.Entry, error) {
	return r.byCode[code], nil
}
func (r refCodes) Import(context.Context, string, string, []resultcode.Entry) (resultcode.ImportResult, error) {
	return resultcode.ImportResult{}, nil
}

func referenceInterpreter(t *testing.T) *Interpreter {
	t.Helper()
	codes := refCodes{byCode: map[string][]resultcode.Entry{}}
	for _, e := range loadReferenceCodes(t) {
		codes.byCode[e.Code] = append(codes.byCode[e.Code], e)
	}
	return NewInterpreter(codes, nil)
}

// parse classifies an answer as the invocation gateway would and hands the
// classification to the adapter, as the provider gateway does.
func parse(t *testing.T, a *Adapter, op pc.Operation, status int, body string) (any, error) {
	t.Helper()
	conn := &connector.Connector{ConnectorID: "conn-test", TenantID: "tenant-test"}
	interp := referenceInterpreter(t).Interpret(context.Background(), conn, nil, status, []byte(body),
		pc.MutatesProvisioningState(op))
	return a.ParseInterpreted(context.Background(), op, interp, status, []byte(body))
}

// statusPlans adds registered STATUS mappings to the plan stub.
type statusPlans struct {
	*stubPlans
	statuses map[string]string
}

func (s statusPlans) ToCanonicalStatus(_ context.Context, status string) pc.ServiceState {
	v, ok := s.statuses[status]
	if !ok {
		return pc.ServiceUnknown
	}
	return CanonicalServiceState(v)
}

func withStatuses(m map[string]string) statusPlans {
	return statusPlans{stubPlans: plans(), statuses: m}
}

// TestCanonicalContractCarriesNoProviderVocabulary is the property the whole
// adapter exists to hold. A SOC is a T-Mobile service-ordering code; if one
// reaches a canonical response, order-management is coupled to T-Mobile.
func TestCanonicalContractCarriesNoProviderVocabulary(t *testing.T) {
	a := New(plans())
	body := `{
		"msisdn":"12065550100",
		"status":"ACTIVE",
		"data":{"planCode":"TMO_UNL_50","socs":"WFCM,TETH,UNKNOWN_SOC","subscriberId":"NX-99"}
	}`

	parsed, err := parse(t, a, pc.OpSubscriberGet, 200, body)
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

// ─── HTTP 200 is not success ─────────────────────────────────────────────────

// TestBusinessFailureOnHTTP200IsNotSuccess is the trap this integration is most
// likely to fall into. Nexus answered "105 — subscriber is not valid" with a 200
// during testing.
func TestBusinessFailureOnHTTP200IsNotSuccess(t *testing.T) {
	a := New(plans())
	_, err := parse(t, a, pc.OpSubscriberGet, 200, `{"resultCode":"105","message":"subscriber is not valid"}`)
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

// TestSwaggerRefusalOnHTTP200IsNotSuccess: the v1 swagger puts the code in a
// resultCode object. Read as a string it was missed, and a refusal with no code
// read is classified as success.
func TestSwaggerRefusalOnHTTP200IsNotSuccess(t *testing.T) {
	a := New(plans())
	for _, op := range []pc.Operation{pc.OpSubscriberGet, pc.OpSubscriberSuspend} {
		_, err := parse(t, a, op, 200,
			`{"resultCode":{"code":"105","message":"subscriber is not valid","partnerTransactionId":"ZNABC"},"result":null}`)
		var canonical *pc.Error
		if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeDeclined || canonical.ProviderCode != "105" {
			t.Fatalf("%s: a 200 carrying resultCode.code 105 must be DECLINED with code 105, got %v", op, err)
		}
	}
}

// TestSwaggerAnswerWithoutACodeIsNotSuccess: resultCode.code is nullable in the
// swagger; an answer that does not say how it went is not a success.
func TestSwaggerAnswerWithoutACodeIsNotSuccess(t *testing.T) {
	a := New(plans())
	_, err := parse(t, a, pc.OpSubscriberGet, 200, `{"resultCode":{"code":null,"message":""},"result":{"msisdn":"12065550100"}}`)
	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeUnmapped {
		t.Fatalf("want UNMAPPED_PROVIDER_ERROR, got %v", err)
	}
}

// A carrier status is another vocabulary: it never stands in for Nexus's own.
func TestCarrierStatusDoesNotStandInForNexusStatus(t *testing.T) {
	a := New(withStatuses(map[string]string{"ACTIVE": "ACTIVE"}))
	parsed, err := parse(t, a, pc.OpSubscriberGet, 200,
		`{"resultCode":{"code":"00"},"result":{"msisdn":"12065550100","carrierStatus":"ACTIVE","carrierSubscriberStatus":"ACTIVE"}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := parsed.(*pc.SubscriberGetResponse).State; got != pc.ServiceUnknown {
		t.Errorf("want UNKNOWN without nexusSubscriberStatus, got %s", got)
	}
}

// Several devices (a TAC query): only what they all share is reported; a flat
// device under result is read too.
func TestDeviceAnswerOnlyReportsWhatIsCertain(t *testing.T) {
	a := New(plans())
	parsed, err := parse(t, a, pc.OpDeviceGet, 200, `{"resultCode":{"code":"00"},"result":{"deviceInfo":[
		{"tac":"35693803","imei":"356938035643809","model":"A","manufacturer":"Samsung"},
		{"tac":"35693803","imei":"356938035643810","model":"B","manufacturer":"Samsung"}]}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	info := parsed.(*pc.DeviceInfo)
	if info.TAC != "35693803" || info.Manufacturer != "Samsung" || info.IMEI != "" || info.Model != "" {
		t.Errorf("want only the shared fields, got %+v", info)
	}

	parsed, err = parse(t, a, pc.OpDeviceGet, 200, `{"resultCode":{"code":"00"},"result":{"imei":"356938035643809","model":"X"}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if info := parsed.(*pc.DeviceInfo); info.IMEI != "356938035643809" || info.Model != "X" {
		t.Errorf("flat device under result not read: %+v", info)
	}
}

// TestSwaggerSubscriberAnswerIsRead: the fields are under result
// (SubscriberInformationResult), and Nexus's own status comes first.
func TestSwaggerSubscriberAnswerIsRead(t *testing.T) {
	a := New(withStatuses(map[string]string{"ACTIVE": "ACTIVE"}))
	parsed, err := parse(t, a, pc.OpSubscriberGet, 200, `{
		"resultCode":{"code":"00","message":"Success"},
		"result":{"msisdn":"12065550100","iccid":"8901260123456789012","nexusSubscriberStatus":"ACTIVE",
			"carrierStatus":"SUSPENDED","planId":"TMO_UNL_50","customerId":42,"embeddedSim":false}
	}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	resp := parsed.(*pc.SubscriberGetResponse)
	if resp.Subscriber.MSISDN != "12065550100" || resp.Subscriber.ICCID != "8901260123456789012" {
		t.Errorf("subscriber not read from result: %+v", resp.Subscriber)
	}
	if resp.State != pc.ServiceActive {
		t.Errorf("want ACTIVE from nexusSubscriberStatus, got %s", resp.State)
	}
	if resp.PlanReference != "prod_unlimited" {
		t.Errorf("planId not mapped: %q", resp.PlanReference)
	}
}

// TestSwaggerWriteAnswerIsRead: a write's result holds the line. resultCode
// echoes our own partnerTransactionId, which is not the provider's reference.
func TestSwaggerWriteAnswerIsRead(t *testing.T) {
	a := New(plans())
	parsed, err := parse(t, a, pc.OpSubscriberSuspend, 200,
		`{"resultCode":{"code":"00","message":"Success","partnerTransactionId":"ZNABCDEFGHIJKLMNOPQRST"},"result":{"msisdn":"12065550100","iccid":"8901260123456789012"}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result := parsed.(*pc.ProvisioningResult)
	if result.Subscriber.MSISDN != "12065550100" {
		t.Errorf("want msisdn from the swagger shape, got %+v", result)
	}
	if result.ProviderReference == "ZNABCDEFGHIJKLMNOPQRST" {
		t.Error("our own echoed partnerTransactionId was reported as the provider's reference")
	}
	if result.Confirmed {
		t.Error("the swagger answer reports no state, so the effect must not be confirmed")
	}
}

// TestUnknownResultCodeOnAReadIsUnmapped: a code the registry does not hold is a
// visible adapter gap, not a default.
func TestUnknownResultCodeOnAReadIsUnmapped(t *testing.T) {
	a := New(plans())
	_, err := parse(t, a, pc.OpSubscriberGet, 200, `{"resultCode":"777","message":"something we have never seen"}`)
	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeUnmapped {
		t.Fatalf("want UNMAPPED_PROVIDER_ERROR, got %v", err)
	}
	if canonical.Retryable {
		t.Error("an unclassifiable answer was marked retryable")
	}
}

// TestUnknownResultCodeOnAWriteIsOutcomeUnknown is the INT-API-016 case. The
// write branches stay honest even though no write is exposed yet.
func TestUnknownResultCodeOnAWriteIsOutcomeUnknown(t *testing.T) {
	a := New(plans())
	for _, op := range []pc.Operation{pc.OpSIMActivate, pc.OpSubscriberSuspend, pc.OpSubscriberRestore} {
		_, err := parse(t, a, op, 200, `{"resultCode":"777"}`)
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

// TestServerErrorOnAWriteIsOutcomeUnknownNotUnavailable: a 5xx on a write may sit
// on top of an applied change; on a read it is simply unavailable.
func TestServerErrorOnAWriteIsOutcomeUnknownNotUnavailable(t *testing.T) {
	a := New(plans())

	_, err := parse(t, a, pc.OpSIMActivate, 503, `{}`)
	var write *pc.Error
	if !errors.As(err, &write) || write.Code != pc.ErrCodeOutcomeUnknown {
		t.Fatalf("write: want OUTCOME_UNKNOWN on 503, got %v", err)
	}
	if write.Retryable {
		t.Error("write: an unknown outcome was marked retryable")
	}

	_, err = parse(t, a, pc.OpSubscriberGet, 503, `{}`)
	var read *pc.Error
	if !errors.As(err, &read) || read.Code != pc.ErrCodeProviderUnavailable {
		t.Fatalf("read: want PROVIDER_UNAVAILABLE on 503, got %v", err)
	}
	if !read.Retryable {
		t.Error("read: a provider outage on a side-effect-free call should retry")
	}
}

// HTTP statuses that never reached business logic. A bare 4xx carrying no
// result code has no meaning in the provider contract, so a read reports it as
// UNMAPPED — never DECLINED (a refusal on the merits) nor NOT_FOUND, neither of
// which is evidenced.
func TestStatusCodeClassification(t *testing.T) {
	a := New(plans())
	cases := []struct {
		status    int
		want      pc.ErrorCode
		retryable bool
	}{
		{401, pc.ErrCodeAuthentication, false},
		{403, pc.ErrCodeAuthentication, false},
		{404, pc.ErrCodeUnmapped, false},
		{429, pc.ErrCodeRateLimited, true},
		{400, pc.ErrCodeUnmapped, false},
	}
	for _, tc := range cases {
		_, err := parse(t, a, pc.OpSubscriberGet, tc.status, `{}`)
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

// Regression: a bare 404 used to surface as DECLINED (HTTP 422, "refused on the
// merits"). A 404 that does carry a registered result code still follows the
// registry, so the safe default does not mask a real provider answer.
func TestBare404OnAReadIsUnmappedButACodedRefusalIsNot(t *testing.T) {
	a := New(plans())

	_, err := parse(t, a, pc.OpSubscriberGet, 404, ``)
	var bare *pc.Error
	if !errors.As(err, &bare) || bare.Code != pc.ErrCodeUnmapped || bare.Retryable {
		t.Fatalf("bare 404: want non-retryable UNMAPPED_PROVIDER_ERROR, got %v", err)
	}

	_, err = parse(t, a, pc.OpSubscriberGet, 404, `{"resultCode":"105","message":"subscriber is not valid"}`)
	var coded *pc.Error
	if !errors.As(err, &coded) || coded.Code != pc.ErrCodeDeclined || coded.ProviderCode != "105" {
		t.Fatalf("404 with registered code 105: want DECLINED from the registry, got %v", err)
	}
}

// TestUndecodableBodyOnAWriteIsOutcomeUnknown: garbage back from a write is not
// evidence the write failed.
func TestUndecodableBodyOnAWriteIsOutcomeUnknown(t *testing.T) {
	a := New(plans())
	_, err := parse(t, a, pc.OpSIMActivate, 200, `<html>gateway error</html>`)
	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeOutcomeUnknown {
		t.Fatalf("want OUTCOME_UNKNOWN, got %v", err)
	}
}

// A read answered as pending has no defined meaning yet; it is not read.
func TestPendingOnAReadIsNotRead(t *testing.T) {
	a := New(withStatuses(map[string]string{"A": "ACTIVE"}))
	_, err := parse(t, a, pc.OpSubscriberGet, 200, `{"result":[{"result":"100","status":"INPROGRESS"}],"status":"A"}`)
	var canonical *pc.Error
	if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeUnmapped {
		t.Fatalf("want UNMAPPED for a pending read, got %v", err)
	}
}

// The legacy entry point must not classify a Nexus answer on its own.
func TestLegacyParseFailsClosed(t *testing.T) {
	a := New(withStatuses(map[string]string{"ACTIVE": "ACTIVE"}))
	for _, op := range a.Operations() {
		_, err := a.Parse(context.Background(), op, 200, []byte(`{"status":"ACTIVE"}`))
		var canonical *pc.Error
		if !errors.As(err, &canonical) || canonical.Code != pc.ErrCodeUnmapped {
			t.Errorf("%s: Parse returned %v; it must refuse rather than guess", op, err)
		}
	}
}

// ─── state mapping: registered STATUS mappings only ──────────────────────────

// TestUnrecognisedStatusIsNeverActive. A wrong ACTIVE is unbilled service or a
// billed customer with no signal. With no registered mapping nothing is ACTIVE —
// not even the literal string "ACTIVE".
// A status Nexus has not been seen to return, or a near miss of one it has, is
// never ACTIVE without a registered mapping. (The three known values are
// translated in code: TestKnownNexusStatusesNeedNoMapping.)
func TestUnrecognisedStatusIsNeverActive(t *testing.T) {
	for _, a := range []*Adapter{New(nil), New(plans()), New(withStatuses(map[string]string{"X": "ACTIVE"}))} {
		for _, status := range []string{"active", "Active", " ACTIVE_", "A", "WEIRD_NEW_STATE", "", "ACTIVE_PENDING_SOMETHING", "0", "SUCCESS"} {
			body := `{"msisdn":"12065550100","status":"` + status + `"}`
			parsed, err := parse(t, a, pc.OpSubscriberGet, 200, body)
			if err != nil {
				t.Fatalf("status %q: unexpected error %v", status, err)
			}
			if got := parsed.(*pc.SubscriberGetResponse).State; got != pc.ServiceUnknown {
				t.Errorf("status %q mapped to %s without a registered mapping, want UNKNOWN", status, got)
			}
		}
	}
}

func TestServiceStateComesFromRegisteredMappings(t *testing.T) {
	a := New(withStatuses(map[string]string{
		"A": "ACTIVE", "S": "suspended", "D": "DEACTIVATED", "P": "PENDING", "BAD": "LIVE", "U": "UNKNOWN",
	}))
	cases := map[string]pc.ServiceState{
		"A":        pc.ServiceActive,
		"S":        pc.ServiceSuspended,
		"D":        pc.ServiceDeactivated,
		"P":        pc.ServicePending,
		"BAD":      pc.ServiceUnknown, // malformed canonical value
		"U":        pc.ServiceUnknown,
		"nonsense": pc.ServiceUnknown, // unmapped
	}
	for status, want := range cases {
		parsed, err := parse(t, a, pc.OpSubscriberGet, 200, `{"status":"`+status+`","msisdn":"1"}`)
		if err != nil {
			t.Fatalf("%q: %v", status, err)
		}
		if got := parsed.(*pc.SubscriberGetResponse).State; got != want {
			t.Errorf("%q: want %s, got %s", status, want, got)
		}
	}
}

func TestStatusUnderDataIsMappedToo(t *testing.T) {
	a := New(withStatuses(map[string]string{"A": "ACTIVE"}))
	parsed, err := parse(t, a, pc.OpSubscriberGet, 200, `{"result":[{"result":"100"}],"data":{"subscriberStatus":"A"}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := parsed.(*pc.SubscriberGetResponse).State; got != pc.ServiceActive {
		t.Errorf("want ACTIVE, got %s", got)
	}
}

// A field of an unexpected type must not turn a success into an error, nor into
// ACTIVE.
func TestOddlyTypedStatusIsUnknownNotAnError(t *testing.T) {
	a := New(withStatuses(map[string]string{"A": "ACTIVE"}))
	parsed, err := parse(t, a, pc.OpSubscriberGet, 200, `{"result":[{"result":"100"}],"status":{"code":"A"}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := parsed.(*pc.SubscriberGetResponse).State; got != pc.ServiceUnknown {
		t.Errorf("want UNKNOWN, got %s", got)
	}
}

// TestWriteWithAnUnreadableStateIsNotConfirmed: asserting the requested outcome
// would be claiming something the provider never said.
func TestWriteWithAnUnreadableStateIsNotConfirmed(t *testing.T) {
	a := New(plans())
	parsed, err := parse(t, a, pc.OpSubscriberSuspend, 200, `{"msisdn":"12065550100"}`)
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
}

func TestConfirmedWriteReportsTheMappedProviderState(t *testing.T) {
	a := New(withStatuses(map[string]string{"ACTIVE": "ACTIVE"}))
	parsed, err := parse(t, a, pc.OpSIMActivate, 200,
		`{"status":"ACTIVE","msisdn":"12065550199","data":{"allocatedMsisdn":"12065550199"}}`)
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

// ─── per-connector binding ───────────────────────────────────────────────────

func TestForConnectorBindsAFreshMapperPerConnector(t *testing.T) {
	perConnector := map[string]string{"conn-a": "ACTIVE", "conn-b": "SUSPENDED"}
	var asked []string
	registered := NewRegistered(func(id string) PlanMapper {
		asked = append(asked, id)
		return withStatuses(map[string]string{"A": perConnector[id]})
	})

	boundA := registered.ForConnector("conn-a").(*Adapter)
	boundB := registered.ForConnector("conn-b").(*Adapter)
	if boundA == boundB || boundA == registered {
		t.Fatal("ForConnector must return a fresh adapter per call")
	}
	if len(asked) != 2 || asked[0] != "conn-a" || asked[1] != "conn-b" {
		t.Errorf("mapper factory asked for %v", asked)
	}
	if registered.plans != nil {
		t.Error("binding leaked a mapper onto the shared registered adapter")
	}

	body := `{"status":"A","msisdn":"1"}`
	a, _ := parse(t, boundA, pc.OpSubscriberGet, 200, body)
	b, _ := parse(t, boundB, pc.OpSubscriberGet, 200, body)
	if a.(*pc.SubscriberGetResponse).State != pc.ServiceActive || b.(*pc.SubscriberGetResponse).State != pc.ServiceSuspended {
		t.Error("each bound adapter must read its own connector's mappings")
	}

	// The registered (unbound) adapter holds no mapper: everything is UNKNOWN.
	u, _ := parse(t, registered, pc.OpSubscriberGet, 200, body)
	if u.(*pc.SubscriberGetResponse).State != pc.ServiceUnknown {
		t.Error("an unbound adapter reported a state")
	}
}

// ─── device capability ───────────────────────────────────────────────────────

// TestDeviceAnswerIsReadFromTheSwaggerShape: result.deviceInfo is a list
// (Nexus API v1 swagger, QueryDeviceResponseDto). Capabilities stay UNKNOWN
// because the swagger only carries them as undocumented name/value pairs: "the
// provider did not say" and "the provider said no" lead to different product
// decisions.
func TestDeviceAnswerIsReadFromTheSwaggerShape(t *testing.T) {
	a := New(plans())
	parsed, err := parse(t, a, pc.OpDeviceGet, 200, `{
		"resultCode":{"code":"00","message":"Success"},
		"result":{"deviceInfo":[{"tac":"35693803","imei":"356938035643809","model":"SM-S921U","manufacturer":"Samsung",
			"deviceGroup":[{"deviceGroupName":"Capabilities","specification":[{"specificationName":"VoLTE","specificationValue":"Y"}]}]}]}
	}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	info := parsed.(*pc.DeviceInfo)
	if info.IMEI != "356938035643809" || info.TAC != "35693803" || info.Model != "SM-S921U" || info.Manufacturer != "Samsung" {
		t.Errorf("device not read from result.deviceInfo[0]: %+v", info)
	}
	for name, c := range map[string]pc.Capable{
		"network": info.NetworkCompatible, "volte": info.VoLTECapable, "wfc": info.WiFiCallingCapable,
		"esim": info.ESIMCapable, "5g": info.FiveGCapable,
	} {
		if c != pc.CapableUnknown {
			t.Errorf("%s: want UNKNOWN until the specification names are documented, got %s", name, c)
		}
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
	if err := registry.Register(NewRegistered(func(string) PlanMapper { return plans() })); err != nil {
		t.Fatalf("registration failed: %v", err)
	}
	found, err := registry.Lookup(pc.CapabilityProvisioning, "nexus")
	if err != nil {
		t.Fatalf("lookup failed: %v", err)
	}
	if found.APIVersion() != apiVersion {
		t.Errorf("api version not pinned: %q", found.APIVersion())
	}
	if !pc.Supports(found, pc.OpSubscriberGet) || !pc.Supports(found, pc.OpDeviceGet) {
		t.Error("registry reports the adapter does not support the canonical reads")
	}
	if _, ok := found.(pc.ConnectionBound); !ok {
		t.Error("the registered adapter is not ConnectionBound, so mappings would be shared across connectors")
	}
	if _, ok := found.(pc.InterpretedParser); !ok {
		t.Error("the registered adapter is not an InterpretedParser, so the registry classification would be bypassed")
	}
}

// TestReferenceRegistryHoldsTheObservedCode: 105, the one code actually observed,
// must classify from the data operators import — there is no table in code.
func TestReferenceRegistryHoldsTheObservedCode(t *testing.T) {
	for _, e := range loadReferenceCodes(t) {
		if e.Code == "105" {
			return
		}
	}
	t.Error("105, the one code actually observed, is missing from reference-data/nexus/result-codes.json")
}

// The statuses Nexus returned on our live test lines are translated without any
// per-tenant mapping (#173), so a new Nexus brand needs none approved.
func TestKnownNexusStatusesNeedNoMapping(t *testing.T) {
	for status, want := range map[string]pc.ServiceState{
		"ACTIVE": pc.ServiceActive, "SUSPEND": pc.ServiceSuspended, "DEACTIVATED": pc.ServiceDeactivated,
	} {
		for _, a := range []*Adapter{New(nil), New(plans())} {
			parsed, err := parse(t, a, pc.OpSubscriberGet, 200, `{"status":"`+status+`","msisdn":"1"}`)
			if err != nil {
				t.Fatal(err)
			}
			if got := parsed.(*pc.SubscriberGetResponse).State; got != want {
				t.Errorf("%s read as %s, want %s", status, got, want)
			}
		}
	}
}
