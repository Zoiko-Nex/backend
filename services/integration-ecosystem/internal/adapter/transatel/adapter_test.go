package transatel

import (
	"context"
	"errors"
	"testing"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// These are unit tests of the adapter's translation rules, run against
// SYNTHETIC bodies written inline. They are not contract tests: no Transatel UK
// response has been captured, and testdata/ stays empty until one is (see
// testdata/README.md). Passing here says the adapter behaves safely on the
// shapes it guesses at — not that the guesses are right.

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
		dommap.KindStatus: {"ACTIVE_LINE": "ACTIVE", "BARRED": "SUSPENDED", "WEIRD": "LIVE"},
		dommap.KindPlan:   {"TSL-UK-10GB": "zm-uk-10gb"},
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
	if len(ops) != 2 || ops[0] != pc.OpSubscriberGet || ops[1] != pc.OpSIMActivate {
		t.Errorf("want subscriber.get and sim.activate only, got %v", ops)
	}
	for _, op := range []pc.Operation{pc.OpSubscriberSuspend, pc.OpSubscriberRestore} {
		if pc.Supports(a, op) {
			t.Errorf("%s has no evidence of its Transatel shape and must stay unsupported", op)
		}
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
		"suspend op":    {pc.OpSubscriberSuspend, &pc.ServiceChangeRequest{}, pc.ErrCodeUnsupported},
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

func TestParseMapsStatusAndPlanThroughRegistry(t *testing.T) {
	body := []byte(`{"iccid":"8944000000000000001","msisdn":"447700900001","status":"ACTIVE_LINE","ratePlan":"TSL-UK-10GB","subscriberId":"sub-1"}`)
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

func TestParseReadsNestedData(t *testing.T) {
	body := []byte(`{"data":{"simSerial":"8944000000000000001","lineStatus":"BARRED"}}`)
	got, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 200, body)
	if err != nil {
		t.Fatal(err)
	}
	r := got.(*pc.SubscriberGetResponse)
	if r.State != pc.ServiceSuspended || r.Subscriber.ICCID != "8944000000000000001" {
		t.Errorf("got %+v", r)
	}
}

// The safety property: nothing reads ACTIVE unless a registered mapping says so.
func TestParseNeverGuessesActive(t *testing.T) {
	cases := map[string]struct {
		connector string
		body      string
	}{
		"unmapped status":          {"conn-uk", `{"status":"ACTIVE"}`},
		"mapping to non-canonical": {"conn-uk", `{"status":"WEIRD"}`},
		"no status field":          {"conn-uk", `{"iccid":"8944000000000000001"}`},
		"other tenant's connector": {"conn-other", `{"status":"ACTIVE_LINE"}`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := bound(c.connector).Parse(context.Background(), pc.OpSubscriberGet, 200, []byte(c.body))
			if err != nil {
				t.Fatal(err)
			}
			if s := got.(*pc.SubscriberGetResponse).State; s != pc.ServiceUnknown {
				t.Errorf("state = %s, want UNKNOWN", s)
			}
		})
	}
	// Unbound / no registry at all.
	got, _ := New(nil).Parse(context.Background(), pc.OpSubscriberGet, 200, []byte(`{"status":"ACTIVE_LINE"}`))
	if s := got.(*pc.SubscriberGetResponse).State; s != pc.ServiceUnknown {
		t.Errorf("unbound state = %s, want UNKNOWN", s)
	}
}

func TestParseDoesNotPassThroughUnmappedPlan(t *testing.T) {
	got, _ := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 200, []byte(`{"ratePlan":"TSL-SECRET"}`))
	if p := got.(*pc.SubscriberGetResponse).PlanReference; p != "" {
		t.Errorf("unmapped provider plan leaked northbound as %q", p)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		want   pc.ErrorCode
	}{
		"401":                 {401, `{"error":"invalid_token"}`, pc.ErrCodeAuthentication},
		"403":                 {403, ``, pc.ErrCodeAuthentication},
		"404 with error body": {404, `{"code":"SIM_NOT_FOUND","message":"unknown sim"}`, pc.ErrCodeNotFound},
		"bare 404":            {404, ``, pc.ErrCodeUnmapped},
		"429":                 {429, ``, pc.ErrCodeRateLimited},
		"503":                 {503, `<html>down</html>`, pc.ErrCodeProviderUnavailable},
		"400":                 {400, `{"code":"BAD"}`, pc.ErrCodeUnmapped},
		"200 not json":        {200, `<html>ok</html>`, pc.ErrCodeUnmapped},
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

func TestProviderErrorCarriedForDiagnostics(t *testing.T) {
	_, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 404,
		[]byte(`{"code":"SIM_NOT_FOUND","message":"unknown sim"}`))
	e := pcErr(t, err)
	if e.ProviderCode != "SIM_NOT_FOUND" || e.ProviderMessage != "unknown sim" {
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
