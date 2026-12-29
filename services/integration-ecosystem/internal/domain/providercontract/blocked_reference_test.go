package providercontract

import (
	"errors"
	"testing"
)

// Issue #226: DXT0001 and DXT0002 (internal SKUs) are refused as a SIM
// activation's plan or billing reference. Synthetic values only.
func TestSIMActivateRefusesInternalSKUReferences(t *testing.T) {
	base := func() SIMActivateRequest {
		return SIMActivateRequest{
			Subscriber:       SubscriberRef{ICCID: "8901260000000000001"},
			PlanReference:    "syn-plan",
			BillingReference: "syn-billing",
			IdempotencyKey:   "syn-key-1",
		}
	}
	ok := base()
	if err := ok.Validate(); err != nil {
		t.Fatalf("ordinary request refused: %v", err)
	}
	for _, tc := range []struct{ plan, billing string }{
		{"DXT0001", "syn-billing"}, {"syn-plan", "DXT0002"}, {"dxt0002", ""}, {" Dxt0001 ", "syn-billing"},
	} {
		r := base()
		r.PlanReference, r.BillingReference = tc.plan, tc.billing
		err := r.Validate()
		var ce *Error
		if !errors.As(err, &ce) || ce.Code != ErrCodeInvalidRequest {
			t.Errorf("plan=%q billing=%q: err = %v, want INVALID_REQUEST", tc.plan, tc.billing, err)
		}
	}
}

func TestIsBlockedManualReference(t *testing.T) {
	for _, v := range []string{"DXT0001", "dxt0002", " DXT0002 "} {
		if !IsBlockedManualReference(v) {
			t.Errorf("%q must be blocked", v)
		}
	}
	for _, v := range []string{"", "DXT0003", "DXT00012", "syn-plan"} {
		if IsBlockedManualReference(v) {
			t.Errorf("%q must not be blocked", v)
		}
	}
}
