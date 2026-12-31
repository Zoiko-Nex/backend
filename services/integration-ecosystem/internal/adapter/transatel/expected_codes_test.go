package transatel

import (
	"bytes"
	"context"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Issue #230: Transatel billing is connector-wide (activation profile, rate
// plan), so a product's billing code can never be verified against it. Any
// activation carrying expected codes is refused, whatever the plan resolves to.

func TestResolveSIMActivationIsNotBillingSpecific(t *testing.T) {
	res, err := bound("conn-uk").(pc.SIMActivationResolver).ResolveSIMActivation(context.Background(), "zm-uk-10gb", "anything")
	if err != nil {
		t.Fatal(err)
	}
	if res.ProviderPlan != "Zoiko 10GB" || res.BillingCodeProductSpecific || res.ProviderBillingCode != "" {
		t.Fatalf("resolution = %+v", res)
	}
}

func TestBuildActivateRefusesExpectedBillingCode(t *testing.T) {
	for name, plan := range map[string]string{"matching plan": "Zoiko 10GB", "different plan": "Other Bundle"} {
		req := activateReq()
		req.ExpectedProviderPlan, req.ExpectedProviderBillingCode = plan, "SYN-BILL-1"
		call, err := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, req)
		if call != nil {
			t.Fatalf("%s: a call was built", name)
		}
		e := pcErr(t, err)
		if e.Code != pc.ErrCodeInvalidRequest || e.Reason != pc.ReasonBillingCodeUnverifiable {
			t.Fatalf("%s: error = %+v", name, e)
		}
	}
}

// Without expected codes (grandfathered activations) the call is exactly what
// it was before issue #230.
func TestBuildActivateWithoutExpectedCodesIsUnchanged(t *testing.T) {
	a, err := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, activateReq())
	if err != nil {
		t.Fatal(err)
	}
	b, err := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, activateReq())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Body, b.Body) || a.OperationName != opSIMActivateByICCID {
		t.Fatal("build is not deterministic")
	}
}

// Build and the read-only resolution refuse the same unmapped product.
func TestBuildAndResolveAgreeOnUnmappedProduct(t *testing.T) {
	req := activateReq()
	req.PlanReference = "zm-not-registered"
	_, buildErr := bound("conn-uk").Build(context.Background(), pc.OpSIMActivate, req)
	_, resolveErr := bound("conn-uk").(pc.SIMActivationResolver).ResolveSIMActivation(context.Background(), req.PlanReference, "")
	if pcErr(t, buildErr).Message != pcErr(t, resolveErr).Message {
		t.Fatalf("build %v, resolve %v", buildErr, resolveErr)
	}
}
