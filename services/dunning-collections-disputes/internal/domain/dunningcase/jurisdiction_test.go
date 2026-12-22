package dunningcase

import (
	"errors"
	"testing"
)

// Legal timings are never guessed: a jurisdiction without a policy cannot get
// a new dunning case (backend #114).
func TestOpenRefusesAJurisdictionWithoutPolicy(t *testing.T) {
	_, _, err := Open("tn_1", "br_1", "ZZ", "inv_1", "cu_1", "ac_1", "USD", "corr", "cause", "user_1", 1000)
	if !errors.Is(err, ErrUnknownJurisdiction) {
		t.Fatalf("got %v, want ErrUnknownJurisdiction", err)
	}
	if _, _, err := Open("tn_1", "br_1", "US", "inv_1", "cu_1", "ac_1", "USD", "corr", "cause", "user_1", 1000); err != nil {
		t.Fatalf("a jurisdiction with a policy must open: %v", err)
	}
}
