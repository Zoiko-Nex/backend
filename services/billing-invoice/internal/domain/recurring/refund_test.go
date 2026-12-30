package recurring

import (
	"errors"
	"testing"
	"time"
)

const planA, planB = "a0000000-0000-0000-0000-000000000001", "b0000000-0000-0000-0000-000000000002"

func terms(rules ...RefundRule) *RefundPolicy {
	return &RefundPolicy{EffectiveFrom: "2027-02-01", Disclosure: "shown", TermsReference: "v1", Reason: "first", Rules: rules}
}

func TestRefundPolicyValidate(t *testing.T) {
	full := RefundRule{Case: CaseNoService, Pays: PaysFull}
	for name, c := range map[string]struct {
		edit func(*RefundPolicy)
		ok   bool
	}{
		"good":               {func(*RefundPolicy) {}, true},
		"starts today":       {func(p *RefundPolicy) { p.EffectiveFrom = "2027-01-05" }, false},
		"starts in past":     {func(p *RefundPolicy) { p.EffectiveFrom = "2026-12-01" }, false},
		"no date":            {func(p *RefundPolicy) { p.EffectiveFrom = "" }, false},
		"not disclosed":      {func(p *RefundPolicy) { p.Disclosure = " " }, false},
		"no terms":           {func(p *RefundPolicy) { p.TermsReference = "" }, false},
		"no reason":          {func(p *RefundPolicy) { p.Reason = "" }, false},
		"no rules":           {func(p *RefundPolicy) { p.Rules = nil }, false},
		"unknown case":       {func(p *RefundPolicy) { p.Rules[0].Case = "X" }, false},
		"unknown pays":       {func(p *RefundPolicy) { p.Rules[0].Pays = "X" }, false},
		"no percentage":      {func(p *RefundPolicy) { p.Rules[0].Pays = PaysPercent }, false},
		"over 100 percent":   {func(p *RefundPolicy) { p.Rules[0].Pays, p.Rules[0].PercentBps = PaysPercent, 10001 }, false},
		"stray percentage":   {func(p *RefundPolicy) { p.Rules[0].PercentBps = 100 }, false},
		"bad product":        {func(p *RefundPolicy) { p.Rules[0].ProductIDs = []string{"x"} }, false},
		"covered twice":      {func(p *RefundPolicy) { p.Rules = append(p.Rules, full) }, false},
		"guarantee, no days": {func(p *RefundPolicy) { p.Rules[0] = RefundRule{Case: CaseGuarantee, Pays: PaysFull} }, false},
		"guarantee":          {func(p *RefundPolicy) { p.Rules[0] = RefundRule{Case: CaseGuarantee, Pays: PaysFull, WithinDays: 14} }, true},
		"product as well": {func(p *RefundPolicy) {
			p.Rules = append(p.Rules, RefundRule{Case: CaseNoService, Pays: PaysNone, ProductIDs: []string{planA}})
		}, true},
	} {
		p := terms(full)
		c.edit(p)
		if err := p.Validate(day("2027-01-05")); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRefundAllowed(t *testing.T) {
	from, to := day("2027-02-01"), day("2027-02-28")
	lines := []BillLine{{SubscriptionID: "1", ProductID: planA, AmountMinorUnits: 2800, From: &from, To: &to},
		{SubscriptionID: "2", ProductID: planB, AmountMinorUnits: 1001, From: &from, To: &to}}
	p := terms(
		RefundRule{Case: CaseNoService, Pays: PaysFull},
		RefundRule{Case: CaseCancelled, Pays: PaysUnusedDays, WithinDays: 30},
		RefundRule{Case: CaseGuarantee, Pays: PaysFull, WithinDays: 14},
		RefundRule{Case: CasePartService, Pays: PaysPercent, PercentBps: 5000, ProofRequired: true},
		RefundRule{Case: CasePartService, Pays: PaysNone, ProductIDs: []string{planA}})
	ended := func(s string) *time.Time { d := day(s); return &d }
	for name, c := range map[string]struct {
		p     *RefundPolicy
		ask   RefundAsk
		want  int64
		proof bool
	}{
		"no service, all":        {p, RefundAsk{Case: CaseNoService}, 3801, true},
		"no service, one plan":   {p, RefundAsk{Case: CaseNoService, SubscriptionID: "2"}, 1001, true},
		"half the month unused":  {p, RefundAsk{Case: CaseCancelled, SubscriptionID: "1", ServiceEndedOn: ended("2027-02-14")}, 1400, false},
		"used to the end":        {p, RefundAsk{Case: CaseCancelled, ServiceEndedOn: ended("2027-02-28")}, 0, false},
		"ended before the month": {p, RefundAsk{Case: CaseCancelled, SubscriptionID: "1", ServiceEndedOn: ended("2027-01-20")}, 2800, false},
		"too late":               {p, RefundAsk{Case: CaseCancelled, DaysSincePaid: 31, ServiceEndedOn: ended("2027-02-14")}, 0, false},
		"last day":               {p, RefundAsk{Case: CaseCancelled, DaysSincePaid: 30, SubscriptionID: "1", ServiceEndedOn: ended("2027-02-27")}, 100, false},
		"product rule wins":      {p, RefundAsk{Case: CasePartService}, 501, true},
		"guarantee, day 14":      {p, RefundAsk{Case: CaseGuarantee, DaysSincePaid: 40, CancelledAfter: map[string]int{"1": 14, "2": 15}}, 2800, false},
		"guarantee, running":     {p, RefundAsk{Case: CaseGuarantee}, 0, false},
		"case not covered":       {p, RefundAsk{Case: CaseOther}, 0, false},
		"no policy":              {nil, RefundAsk{Case: CaseNoService}, 0, true},
	} {
		got, proof, err := c.p.Allowed(c.ask, lines, 3801, "USD")
		if err != nil || got != c.want || proof != c.proof {
			t.Errorf("%s: %d proof %v err %v, want %d %v", name, got, proof, err, c.want, c.proof)
		}
	}
	if _, _, err := p.Allowed(RefundAsk{Case: CaseCancelled}, lines, 3801, "USD"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unused days without an end date: %v", err)
	}
}

// Credits that add up to the bill carry exactly its tax, however they are split.
func TestCreditTaxAddsUp(t *testing.T) {
	const total, billTax = 2200, 200
	for _, parts := range [][]int64{{2200}, {733, 733, 734}, {1, 2199}, {1099, 1, 1100}} {
		var before, taxed int64
		for _, c := range parts {
			tax, err := CreditTax(c, before, taxed, billTax, total, "USD")
			if err != nil || tax < 0 || tax >= c {
				t.Fatalf("%v: credit %d tax %d %v", parts, c, tax, err)
			}
			before, taxed = before+c, taxed+tax
		}
		if taxed != billTax {
			t.Errorf("%v carry %d tax, want %d", parts, taxed, billTax)
		}
	}
}
