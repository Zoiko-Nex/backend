package nexus

import (
	"bytes"
	"context"
	"errors"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Issue #230: expected provider codes are compared with the values this
// adapter resolves, inside Build, before a call exists. Synthetic values only;
// the plan and billing values come from plans() in adapter_test.go.

func expectedReq(plan, billing string) *pc.SIMActivateRequest {
	return &pc.SIMActivateRequest{Subscriber: ref(), PlanReference: "prod_unlimited",
		BillingReference: "billing_standard", PostalCode: "10001", IdempotencyKey: "idem-1",
		ExpectedProviderPlan: plan, ExpectedProviderBillingCode: billing}
}

func reasonOf(t *testing.T, err error) *pc.Error {
	t.Helper()
	var canonical *pc.Error
	if !errors.As(err, &canonical) {
		t.Fatalf("want *providercontract.Error, got %v", err)
	}
	return canonical
}

func TestActivateWithMatchingExpectedCodesBuildsTheSameCall(t *testing.T) {
	plain, err := New(plans()).Build(context.Background(), pc.OpSIMActivate, expectedReq("", ""))
	if err != nil {
		t.Fatal(err)
	}
	checked, err := New(plans()).Build(context.Background(), pc.OpSIMActivate, expectedReq("TMO_UNL_50", "83000001"))
	if err != nil {
		t.Fatal(err)
	}
	// The expected codes never reach the provider: same body, same key, so the
	// invocation layer's request fingerprint is unchanged.
	if !bytes.Equal(plain.Body, checked.Body) || plain.IdempotencyKey != checked.IdempotencyKey ||
		plain.OperationName != checked.OperationName || len(plain.Headers) != len(checked.Headers) {
		t.Fatalf("expected codes changed the provider call:\n%s\n%s", plain.Body, checked.Body)
	}
	if bytes.Contains(checked.Body, []byte("expected")) {
		t.Fatal("expected codes leaked into the provider body")
	}
}

func TestActivateRefusesMismatchedExpectedCodesBeforeBuilding(t *testing.T) {
	for name, req := range map[string]*pc.SIMActivateRequest{
		"plan differs":    expectedReq("TMO_OTHER", "83000001"),
		"billing differs": expectedReq("TMO_UNL_50", "83000099"),
		"both differ":     expectedReq("TMO_OTHER", "83000099"),
		"case differs":    expectedReq("tmo_unl_50", "83000001"),
		"unmapped billing ref": func() *pc.SIMActivateRequest {
			r := expectedReq("TMO_UNL_50", "83000001")
			r.BillingReference = "nobody_mapped"
			return r
		}(),
	} {
		call, err := New(plans()).Build(context.Background(), pc.OpSIMActivate, req)
		if call != nil {
			t.Fatalf("%s: a call was built", name)
		}
		e := reasonOf(t, err)
		if e.Code != pc.ErrCodeInvalidRequest {
			t.Fatalf("%s: code = %s", name, e.Code)
		}
		if name != "unmapped billing ref" && e.Reason != pc.ReasonProviderCodeMismatch {
			t.Fatalf("%s: reason = %q", name, e.Reason)
		}
		if bytes.Contains([]byte(e.Message), []byte("TMO_UNL_50")) || bytes.Contains([]byte(e.Message), []byte("83000001")) {
			t.Fatalf("%s: refusal discloses a provider value: %s", name, e.Message)
		}
	}
}

// The read-only resolution and the build resolve the same values.
func TestResolveSIMActivationMatchesBuild(t *testing.T) {
	res, err := New(plans()).ResolveSIMActivation(context.Background(), "prod_unlimited", "billing_standard")
	if err != nil {
		t.Fatal(err)
	}
	if res.ProviderPlan != "TMO_UNL_50" || res.ProviderBillingCode != "83000001" || !res.BillingCodeProductSpecific {
		t.Fatalf("resolution = %+v", res)
	}
	if _, err := New(plans()).Build(context.Background(), pc.OpSIMActivate,
		expectedReq(res.ProviderPlan, res.ProviderBillingCode)); err != nil {
		t.Fatalf("build refused the values resolution returned: %v", err)
	}
	for _, refs := range [][2]string{{"prod_nobody_mapped", "billing_standard"}, {"prod_unlimited", "nobody_mapped"}, {"prod_unlimited", ""}} {
		if _, err := New(plans()).ResolveSIMActivation(context.Background(), refs[0], refs[1]); reasonOf(t, err).Code != pc.ErrCodeInvalidRequest {
			t.Fatalf("%v: want INVALID_REQUEST", refs)
		}
	}
	if _, err := New(nil).ResolveSIMActivation(context.Background(), "prod_unlimited", "billing_standard"); err == nil {
		t.Fatal("resolution without a plan mapper succeeded")
	}
}
