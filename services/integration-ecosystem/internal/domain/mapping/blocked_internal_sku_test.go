package mapping

import (
	"errors"
	"testing"
)

// Issue #226: no mapping entry translates DXT0001 or DXT0002 to or from a
// provider value. Synthetic values only.
func TestEntryRefusesInternalSKUs(t *testing.T) {
	for _, tc := range []struct{ canonical, provider string }{
		{"DXT0001", "SYN-PROVIDER-1"}, {"syn-plan", "DXT0002"}, {" dxt0002 ", "SYN-PROVIDER-1"}, {"syn-plan", "Dxt0001"},
	} {
		e := Entry{Kind: KindPlan, CanonicalValue: tc.canonical, ProviderValue: tc.provider}
		if err := e.Validate(); !errors.Is(err, ErrBlockedInternalSKU) {
			t.Errorf("%q → %q: err = %v, want ErrBlockedInternalSKU", tc.canonical, tc.provider, err)
		}
	}
	if err := (Entry{Kind: KindPlan, CanonicalValue: "syn-plan", ProviderValue: "SYN-PROVIDER-1"}).Validate(); err != nil {
		t.Fatalf("ordinary entry refused: %v", err)
	}
}
