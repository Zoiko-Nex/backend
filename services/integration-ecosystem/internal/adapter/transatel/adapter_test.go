package transatel

import (
	"context"
	"errors"
	"fmt"
	"testing"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Unit tests of the adapter's translation rules, on bodies written inline in the
// shape of Transatel's public spec (connectivity-management subscribers 1.43).
// spec_test.go runs the spec's own published examples. Neither is a capture
// from our account: see testdata/README.md.

// fakeMappings answers per connector, so binding can be tested.
type fakeMappings map[string]map[dommap.Kind]map[string]string

// ResolveForward inverts the same table: a test mapping is one-to-one.
func (f fakeMappings) ResolveForward(_ context.Context, connectorID string, kind dommap.Kind, canonical string) (string, error) {
	for provider, c := range f[connectorID][kind] {
		if c == canonical {
			return provider, nil
		}
	}
	return "", errors.New("not mapped")
}

func (f fakeMappings) ResolveReverse(_ context.Context, connectorID string, kind dommap.Kind, v string) (string, error) {
	if c, ok := f[connectorID][kind][v]; ok {
		return c, nil
	}
	return "", errors.New("not mapped")
}

var mappings = fakeMappings{
	"conn-uk": {
		// Service profile (provider value) to product; names from the UK
		// account's Service Profile & Rate Plan Register.
		dommap.KindPlan:        {"Zoiko 10GB": "zm-uk-10gb"},
		dommap.KindBillingCode: {"MVNA Wholesale PAYM 7": "transatel.rate_plan", "Commercial Zoiko": "transatel.activation_profile"},
	},
}

func bound(connectorID string) pc.Adapter { return New(mappings).ForConnector(connectorID) }

func pcErr(t *testing.T, err error) *pc.Error {
	t.Helper()
	var e *pc.Error
	if !errors.As(err, &e) {
		t.Fatalf("want *providercontract.Error, got %T: %v", err, err)
	}
	return e
}

func TestIdentity(t *testing.T) {
	a := New(nil)
	if a.Provider() != "transatel" || a.Capability() != pc.CapabilityProvisioning {
		t.Fatalf("provider/capability = %s/%s", a.Provider(), a.Capability())
	}
	if !IsProvider(" Transatel ") {
		t.Error("IsProvider must ignore case and surrounding space")
	}
	ops := a.Operations()
	if len(ops) != 5 {
		t.Errorf("want get, activate, suspend, restore, terminate, got %v", ops)
	}
	if pc.Supports(a, pc.OpDeviceGet) {
		t.Error("device lookup is not a Transatel operation")
	}
}

func TestBuildPrefersICCID(t *testing.T) {
	call, err := bound("conn-uk").Build(context.Background(), pc.OpSubscriberGet,
		&pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{ICCID: "8944000000000000001", MSISDN: "447700900001"}})
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opSubscriberGetByICCID || call.PathParams["iccid"] != "8944000000000000001" {
		t.Errorf("got %s %v", call.OperationName, call.PathParams)
	}
	if len(call.Body) != 0 {
		t.Error("a lookup carries no body")
	}
	if call.IdempotencyKey != "" {
		t.Error("a read needs no idempotency key")
	}
}

func TestBuildFallsBackToMSISDN(t *testing.T) {
	call, err := bound("conn-uk").Build(context.Background(), pc.OpSubscriberGet,
		&pc.SubscriberGetRequest{Subscriber: pc.SubscriberRef{MSISDN: "447700900001"}})
	if err != nil {
		t.Fatal(err)
	}
	if call.OperationName != opSubscriberGetByMSISDN || call.PathParams["msisdn"] != "447700900001" {
		t.Errorf("got %s %v", call.OperationName, call.PathParams)
	}
}

func TestBuildRefuses(t *testing.T) {
	a := bound("conn-uk")
	cases := map[string]struct {
		op   pc.Operation
		req  any
		want pc.ErrorCode
	}{
		"no identifier": {pc.OpSubscriberGet, &pc.SubscriberGetRequest{}, pc.ErrCodeInvalidRequest},
		"wrong type":    {pc.OpSubscriberGet, &pc.DeviceGetRequest{IMEI: "1"}, pc.ErrCodeInvalidRequest},
		"device op":     {pc.OpDeviceGet, &pc.DeviceGetRequest{IMEI: "1"}, pc.ErrCodeUnsupported},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := a.Build(context.Background(), c.op, c.req)
			if got := pcErr(t, err).Code; got != c.want {
				t.Errorf("code = %s, want %s", got, c.want)
			}
		})
	}
}

func TestParseReadsSpecFields(t *testing.T) {
	body := []byte(`{"mvnoRef":"Zoiko","simSerial":"8944000000000000001","msisdn":"447700900001","subscriberNumber":"sub-1","status":"Active","ratePlan":"MVNA Wholesale PAYM 7","serviceProfile":"Zoiko 10GB"}`)
	got, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 200, body)
	if err != nil {
		t.Fatal(err)
	}
	r := got.(*pc.SubscriberGetResponse)
	if r.State != pc.ServiceActive || r.PlanReference != "zm-uk-10gb" || r.ProviderReference != "sub-1" {
		t.Errorf("got %+v", r)
	}
	if r.Subscriber.ICCID != "8944000000000000001" || r.Subscriber.MSISDN != "447700900001" {
		t.Errorf("subscriber = %+v", r.Subscriber)
	}
}

// Every value of the spec's status enum is translated, and only the three that
// describe service read as a canonical state.
func TestLineStatesCoverSpecEnum(t *testing.T) {
	want := map[string]pc.ServiceState{
		"Active": pc.ServiceActive, "Suspended": pc.ServiceSuspended, "Operator_Barred": pc.ServiceSuspended,
		"Tariff_Holiday": pc.ServiceSuspended, "Terminated": pc.ServiceDeactivated,
		"Available": pc.ServiceUnknown, "Loaded": pc.ServiceUnknown, "Pre-Activated": pc.ServiceUnknown, "TestMode": pc.ServiceUnknown,
	}
	if len(lineStates) != len(want) {
		t.Errorf("lineStates has %d entries, the spec enum has %d", len(lineStates), len(want))
	}
	for status, state := range want {
		got, _ := New(nil).Parse(context.Background(), pc.OpSubscriberGet, 200, []byte(`{"status":"`+status+`"}`))
		if s := got.(*pc.SubscriberGetResponse).State; s != state {
			t.Errorf("%s reads %s, want %s", status, s, state)
		}
	}
}

// The safety property: nothing reads ACTIVE unless Transatel said exactly Active.
func TestParseNeverGuessesActive(t *testing.T) {
	for name, body := range map[string]string{
		"upper case":      `{"status":"ACTIVE"}`,
		"lower case":      `{"status":"active"}`,
		"unknown value":   `{"status":"Live"}`,
		"no status field": `{"simSerial":"8944000000000000001"}`,
		"other key":       `{"lineStatus":"Active"}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 200, []byte(body))
			if err != nil {
				t.Fatal(err)
			}
			if s := got.(*pc.SubscriberGetResponse).State; s != pc.ServiceUnknown {
				t.Errorf("state = %s, want UNKNOWN", s)
			}
		})
	}
}

func TestParseDoesNotPassThroughUnmappedPlan(t *testing.T) {
	got, _ := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 200, []byte(`{"ratePlan":"MVNA Wholesale PAYM 7","serviceProfile":"Zoiko Secret"}`))
	if p := got.(*pc.SubscriberGetResponse).PlanReference; p != "" {
		t.Errorf("unmapped provider plan leaked northbound as %q", p)
	}
}

func problem(status int, title, detail string) string {
	return fmt.Sprintf(`{"type":"https://api.transatel.com/x#errors/%s","title":%q,"status":%d,"detail":%q,"path":"/x"}`, title, title, status, detail)
}

func TestParseErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		want   pc.ErrorCode
	}{
		"401":                      {401, problem(401, "UNAUTHORIZED", "no valid token"), pc.ErrCodeAuthentication},
		"403 not permitted":        {403, problem(403, "INSUFFICIENT_PERMISSION", "not allowed with current scope"), pc.ErrCodeAuthentication},
		"subscriber not found 400": {400, problem(400, "SUBSCRIBER_NOT_FOUND", "Subscriber is unknown"), pc.ErrCodeNotFound},
		"subscriber not found 404": {404, problem(404, "SUBSCRIBER_NOT_FOUND", "Subscriber is unknown"), pc.ErrCodeNotFound},
		"404 is a wrong path":      {404, problem(404, "NOT_FOUND", "URL does not map any operation"), pc.ErrCodeUnmapped},
		"bare 404":                 {404, ``, pc.ErrCodeUnmapped},
		"405 wrong method":         {405, problem(405, "METHOD_NOT_ALLOWED", ""), pc.ErrCodeUnmapped},
		"429":                      {429, problem(429, "TOO_MANY_REQUESTS", ""), pc.ErrCodeRateLimited},
		"501 not for this account": {501, problem(501, "NOT_IMPLEMENTED", "Service access is not permitted"), pc.ErrCodeUnsupported},
		"503":                      {503, `<html>down</html>`, pc.ErrCodeProviderUnavailable},
		"400 other":                {400, problem(400, "BAD_REQUEST", "Invalid request"), pc.ErrCodeUnmapped},
		"200 not json":             {200, `<html>ok</html>`, pc.ErrCodeUnmapped},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, c.status, []byte(c.body))
			e := pcErr(t, err)
			if e.Code != c.want {
				t.Errorf("code = %s, want %s", e.Code, c.want)
			}
			if e.Retryable != c.want.Retryable() {
				t.Errorf("retryable must derive from the code")
			}
		})
	}
}

// The RFC 7807 title is the provider code, detail the message.
func TestProviderErrorCarriedForDiagnostics(t *testing.T) {
	_, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 400,
		[]byte(problem(400, "SUBSCRIBER_NOT_FOUND", "Subscriber is unknown")))
	e := pcErr(t, err)
	if e.ProviderCode != "SUBSCRIBER_NOT_FOUND" || e.ProviderMessage != "Subscriber is unknown" {
		t.Errorf("got %+v", e)
	}
}

// ForConnector must return a fresh value so one tenant's binding can never
// answer for another's.
func TestForConnectorIsFresh(t *testing.T) {
	reg := New(mappings)
	a, b := reg.ForConnector("conn-uk"), reg.ForConnector("conn-other")
	if a == b || a == pc.Adapter(reg) {
		t.Fatal("ForConnector must return a new value per call")
	}
	if reg.connectorID != "" {
		t.Error("binding must not mutate the registered adapter")
	}
}
