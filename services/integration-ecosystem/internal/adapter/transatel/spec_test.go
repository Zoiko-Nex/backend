package transatel

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Runs the examples published in Transatel's connectivity-management
// subscribers spec (1.43), saved unchanged in testdata/spec. They are the
// provider's documented shapes, not captures from our account, so readiness
// does not count them as captured fixtures.

func specBody(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "spec", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSpecSubscriberExample(t *testing.T) {
	got, err := bound("conn-uk").Parse(context.Background(), pc.OpSubscriberGet, 200, specBody(t, "subscriber_get_200.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := got.(*pc.SubscriberGetResponse)
	if r.State != pc.ServiceActive || r.Subscriber.ICCID != "8944133397300000000" || r.Subscriber.MSISDN != "33612345678" {
		t.Errorf("got %+v", r)
	}
	// The example's rate plan is not one of ours, so it must not leak through.
	if r.PlanReference != "" {
		t.Errorf("unmapped example plan read as %q", r.PlanReference)
	}
}

func TestSpecActivationExample(t *testing.T) {
	got, err := bound("conn-uk").Parse(context.Background(), pc.OpSIMActivate, 201, specBody(t, "activate_201.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := got.(*pc.ProvisioningResult)
	if r.State != pc.ServicePending || r.Confirmed || r.ProviderReference != "c1e2fac8-0572-4e2c-a487-c3cc5cbbc85c" {
		t.Errorf("got %+v", r)
	}
}

func TestSpecErrorExamples(t *testing.T) {
	cases := []struct {
		file   string
		op     pc.Operation
		status int
		want   pc.ErrorCode
		title  string
	}{
		{"subscriber_get_400.json", pc.OpSubscriberGet, 400, pc.ErrCodeUnmapped, "BAD_REQUEST"},
		{"subscriber_get_403.json", pc.OpSubscriberGet, 403, pc.ErrCodeAuthentication, "INSUFFICIENT_PERMISSION"},
		{"subscriber_get_500.json", pc.OpSubscriberGet, 500, pc.ErrCodeProviderUnavailable, "INTERNAL_ERROR"},
		{"subscriber_get_501.json", pc.OpSubscriberGet, 501, pc.ErrCodeUnsupported, "NOT_IMPLEMENTED"},
		{"activate_400.json", pc.OpSIMActivate, 400, pc.ErrCodeDeclined, "BAD_REQUEST"},
		{"activate_409.json", pc.OpSIMActivate, 409, pc.ErrCodeDeclined, "CONFLICT"},
		{"activate_500.json", pc.OpSIMActivate, 500, pc.ErrCodeOutcomeUnknown, "INTERNAL_ERROR"},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			_, err := bound("conn-uk").Parse(context.Background(), c.op, c.status, specBody(t, c.file))
			e := pcErr(t, err)
			if e.Code != c.want || e.ProviderCode != c.title || e.ProviderMessage == "" {
				t.Errorf("got %s %q %q, want %s %q with a message", e.Code, e.ProviderCode, e.ProviderMessage, c.want, c.title)
			}
		})
	}
}
