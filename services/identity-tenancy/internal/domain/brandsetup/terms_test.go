package brandsetup

import (
	"testing"
	"time"
)

func TestTermsOnUsesWhatAppliesThatDay(t *testing.T) {
	setup := func(seller string, docs map[string]Document) Setup {
		return Setup{Content: Content{Companies: map[string]Company{"SELLER": {LegalName: seller}}, Documents: docs}}
	}
	approved := []Setup{
		setup("New Inc", map[string]Document{"TERMS": {Version: "2", EffectiveFrom: "2027-02-01"}}),
		setup("Old Inc", map[string]Document{"TERMS": {Version: "1", EffectiveFrom: "2026-01-01"}, "REFUND_POLICY": {Version: "1", EffectiveFrom: "2026-01-01"}}),
	}
	for day, want := range map[string]string{"2025-12-31": "", "2027-01-31": "1", "2027-02-01": "2"} {
		at, _ := time.Parse(time.DateOnly, day)
		got := TermsOn(approved, at)
		if got.Documents["TERMS"].Version != want || got.Seller != "New Inc" {
			t.Errorf("%s: %+v, want terms %q", day, got, want)
		}
		if _, ok := got.Documents["REFUND_POLICY"]; ok {
			t.Errorf("%s: a document that was taken away is still in use", day)
		}
	}
	if got := TermsOn(nil, time.Now()); got.Seller != "" || len(got.Documents) != 0 {
		t.Errorf("nothing approved: %+v", got)
	}
}
