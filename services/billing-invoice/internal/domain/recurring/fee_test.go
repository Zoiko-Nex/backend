package recurring

import (
	"testing"
	"time"
)

func charge(edit ...func(*FeeRule)) FeeRule {
	signed := SignOff{By: "someone", On: "2027-01-02", Reference: "ref"}
	at := time.Now()
	r := FeeRule{ID: "c", Type: FeeActivation, Version: 1, Kind: FeeCharges, EffectiveFrom: "2027-02-01", Status: FeePublished, PublishedAt: &at,
		FeeTerms: FeeTerms{AmountMinorUnits: 500, CurrencyCode: "USD", Label: "Activation", Disclosure: "shown", TermsReference: "t",
			SellerLegalName: "Seller Inc.", TaxCategory: "TELECOM", Commercial: signed, Finance: signed,
			Legal: []LegalReview{{Jurisdiction: "US-NY", By: "lawyer", On: "2027-01-02", Source: "statute", ValidUntil: "2027-12-31"}}}}
	for _, e := range edit {
		e(&r)
	}
	return r
}

func late(r *FeeRule) {
	grace := 5
	r.Type, r.AmountMinorUnits, r.PercentBps, r.MaxMinorUnits, r.GraceDays, r.ProductIDs = FeeLatePayment, 0, 150, 1000, &grace, []string{planA}
}

func TestFeeRuleMissing(t *testing.T) {
	for name, c := range map[string]struct {
		rule FeeRule
		want int
	}{
		"complete":            {charge(), 0},
		"complete late":       {charge(late), 0},
		"starts today":        {charge(func(r *FeeRule) { r.EffectiveFrom = "2027-01-05" }), 1},
		"no amount":           {charge(func(r *FeeRule) { r.AmountMinorUnits = 0 }), 1},
		"no seller":           {charge(func(r *FeeRule) { r.SellerLegalName = "" }), 1},
		"no finance":          {charge(func(r *FeeRule) { r.Finance.By = "" }), 1},
		"signed tomorrow":     {charge(func(r *FeeRule) { r.Commercial.On = "2027-01-06" }), 1},
		"no legal review":     {charge(func(r *FeeRule) { r.Legal = nil }), 1},
		"review ends first":   {charge(func(r *FeeRule) { r.Legal[0].ValidUntil = "2027-01-31" }), 1},
		"over the legal most": {charge(func(r *FeeRule) { r.Legal[0].MaxMinorUnits = 499 }), 1},
		"state twice":         {charge(func(r *FeeRule) { r.Legal = append(r.Legal, r.Legal[0]) }), 1},
		"late, every plan":    {charge(late, func(r *FeeRule) { r.ProductIDs = nil }), 1},
		"late, no grace":      {charge(late, func(r *FeeRule) { r.GraceDays = nil }), 1},
		"late, no limit":      {charge(late, func(r *FeeRule) { r.MaxMinorUnits = 0 }), 1},
		"a promise": {FeeRule{Type: FeeSIMCard, Kind: FeePromised, EffectiveFrom: "2027-02-01", FeeTerms: FeeTerms{Label: "SIM card",
			Disclosure: "free", TermsReference: "t", Commercial: SignOff{By: "a", On: "2027-01-02", Reference: "r"}}}, 0},
	} {
		if err := c.rule.ValidateDraft(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := c.rule.Missing("2027-01-05"); len(got) != c.want {
			t.Errorf("%s: %q, want %d", name, got, c.want)
		}
	}
	for name, edit := range map[string]func(*FeeRule){
		"unknown type":         func(r *FeeRule) { r.Type = "HANDLING" },
		"negative":             func(r *FeeRule) { r.AmountMinorUnits = -1 },
		"percent off late":     func(r *FeeRule) { r.AmountMinorUnits, r.PercentBps = 0, 100 },
		"a promise at a price": func(r *FeeRule) { r.Kind = FeePromised },
		"bad plan":             func(r *FeeRule) { r.ProductIDs = []string{"x"} },
	} {
		if r := charge(edit); r.ValidateDraft() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPickFee(t *testing.T) {
	promise := func(status, retired string) FeeRule {
		return charge(func(r *FeeRule) {
			r.Kind, r.Status, r.RetiredOn, r.EffectiveFrom = FeePromised, status, retired, "2027-02-10"
		})
	}
	is := func(s string) func(*FeeRule) { return func(r *FeeRule) { r.Status = s } }
	v2 := charge(func(r *FeeRule) { r.ID, r.Version, r.EffectiveFrom = "v2", 2, "2027-03-01" })
	planOnly := charge(func(r *FeeRule) { r.ID, r.ProductIDs = "plan", []string{planA} })
	for name, c := range map[string]struct {
		rules             []FeeRule
		state, joined, on string
		want, why         string
	}{
		"in force":                 {[]FeeRule{charge()}, "US-NY", "2027-02-01", "2027-02-01", "c", ""},
		"nothing written":          {nil, "US-NY", "2027-02-01", "2027-02-01", "", NoFeeOff},
		"never published":          {[]FeeRule{charge(func(r *FeeRule) { r.PublishedAt = nil })}, "US-NY", "2027-02-01", "2027-02-01", "", NoFeeOff},
		"joined before it":         {[]FeeRule{charge()}, "US-NY", "2027-01-31", "2027-02-05", "", NoFeeOff},
		"later version, old terms": {[]FeeRule{v2, charge()}, "US-NY", "2027-02-20", "2027-03-05", "c", ""},
		"later version, new terms": {[]FeeRule{v2, charge()}, "US-NY", "2027-03-01", "2027-03-05", "v2", ""},
		"suspended, no fallback":   {[]FeeRule{charge(func(r *FeeRule) { r.Version = 2; r.Status = FeeSuspended }), charge()}, "US-NY", "2027-03-01", "2027-03-05", "", NoFeeOff},
		"retired":                  {[]FeeRule{charge(is(FeeRetired))}, "US-NY", "2027-02-01", "2027-02-05", "", NoFeeOff},
		"state not reviewed":       {[]FeeRule{charge()}, "US-CA", "2027-02-01", "2027-02-01", "", NoFeeNoLegalReview},
		"country only":             {[]FeeRule{charge()}, "US", "2027-02-01", "2027-02-01", "", NoFeeNoLegalReview},
		"review ended":             {[]FeeRule{charge()}, "US-NY", "2027-02-01", "2028-01-01", "", NoFeeLegalExpired},
		"the plan's own rule":      {[]FeeRule{charge(), planOnly}, "US-NY", "2027-02-01", "2027-02-01", "plan", ""},
		"promise wins":             {[]FeeRule{charge(), promise(FeePublished, "")}, "US-NY", "2027-02-01", "2027-02-10", "", NoFeePromised},
		"promise not started":      {[]FeeRule{charge(), promise(FeePublished, "")}, "US-NY", "2027-02-01", "2027-02-09", "c", ""},
		"promise joined under":     {[]FeeRule{charge(), promise(FeeRetired, "2027-02-20")}, "US-NY", "2027-02-15", "2027-03-01", "", NoFeePromised},
		"promise gone":             {[]FeeRule{charge(), promise(FeeRetired, "2027-02-20")}, "US-NY", "2027-02-20", "2027-03-01", "c", ""},
	} {
		r, why := PickFee(c.rules, FeeActivation, planA, c.state, c.joined, c.on)
		got := ""
		if r != nil {
			got = r.ID
		}
		if got != c.want || why != c.why {
			t.Errorf("%s: %q %q, want %q %q", name, got, why, c.want, c.why)
		}
	}
}

func TestFeeAmount(t *testing.T) {
	r := charge(late)
	for base, want := range map[int64]int64{2200: 33, 100000: 1000, 0: 0} {
		if got, err := r.Amount(base, "US-NY"); err != nil || got != want {
			t.Errorf("1.5%% of %d: %d %v, want %d", base, got, err, want)
		}
	}
	r.Legal[0].MaxMinorUnits = 20
	if got, _ := r.Amount(2200, "US-NY"); got != 20 {
		t.Errorf("over the state's limit: %d", got)
	}
}
