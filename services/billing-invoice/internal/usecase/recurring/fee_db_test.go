package recurring

import (
	"testing"
	"time"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// fee publishes a rule that starts tomorrow and moves the clock there.
func (b *bench) fee(feeType string, terms dom.FeeTerms) *dom.FeeRule {
	b.t.Helper()
	signed := dom.SignOff{By: "someone", On: "2027-01-02", Reference: "ref"}
	terms.CurrencyCode, terms.Label, terms.Disclosure, terms.TermsReference = "USD", feeType, "shown", "t"
	terms.SellerLegalName, terms.TaxCategory, terms.Commercial, terms.Finance = "Seller Inc.", "TELECOM", signed, signed
	terms.Legal = []dom.LegalReview{{Jurisdiction: "US-NY", By: "lawyer", On: "2027-01-02", Source: "statute", ValidUntil: "2027-12-31"}}
	r, err := b.DraftFeeRule(b.ctx, dom.FeeRule{TenantID: b.tenant, BrandID: b.brand, Type: feeType, Kind: dom.FeeCharges,
		EffectiveFrom: b.now.AddDate(0, 0, 1).Format(time.DateOnly), FeeTerms: terms, CreatedBy: "writer"})
	b.must(err)
	r, err = b.MoveFeeRule(b.ctx, b.tenant, r.ID, dom.FeePublished, "approved", "publisher")
	b.must(err)
	b.now = b.now.AddDate(0, 0, 1)
	return r
}

func TestDBFees(t *testing.T) {
	b := newBench(t, true)
	event := func(plan, ref string) FeeEvent {
		return FeeEvent{TenantID: b.tenant, Type: dom.FeeActivation, Reference: ref, SubscriptionID: plan, OccurredAt: b.now, NoHold: true}
	}
	early := b.plan(b.product(2000), uuid.NewString(), uuid.NewString())
	out, err := b.ChargeFee(b.ctx, event(early.ID, "a0"))
	b.must(err)
	if out.Charged || out.Reason != dom.NoFeeOff {
		t.Fatalf("nothing published: %+v", out)
	}

	draft, err := b.DraftFeeRule(b.ctx, dom.FeeRule{TenantID: b.tenant, BrandID: b.brand, Type: dom.FeeActivation, Kind: dom.FeeCharges,
		EffectiveFrom: "2027-02-01", FeeTerms: dom.FeeTerms{AmountMinorUnits: 500}, CreatedBy: "writer"})
	b.must(err)
	_, err = b.MoveFeeRule(b.ctx, b.tenant, draft.ID, dom.FeePublished, "go", "publisher")
	b.wants("published with no sign-off", err, dom.ErrInvalid)
	rule := b.fee(dom.FeeActivation, dom.FeeTerms{AmountMinorUnits: 500})
	if _, err = b.pool.Exec(b.ctx, `UPDATE billing.fee_rules SET terms = '{}' WHERE fee_rule_id = $1`, rule.ID); err == nil {
		t.Fatal("published terms were edited")
	}
	_, err = b.MoveFeeRule(b.ctx, uuid.NewString(), rule.ID, dom.FeeSuspended, "why", "x")
	b.wants("another tenant suspends it", err, dom.ErrNotFound)

	out, err = b.ChargeFee(b.ctx, event(early.ID, "a0"))
	b.must(err)
	if out.Charged {
		t.Fatal("a later fee reached a customer who joined before it")
	}
	account := uuid.NewString()
	s := b.plan(b.product(2000), account, uuid.NewString())
	held := event(s.ID, "a1")
	held.NoHold = false
	_, err = b.ChargeFee(b.ctx, held)
	b.wants("holds not checked", err, dom.ErrInvalid)
	other := event(s.ID, "a1")
	other.TenantID = uuid.NewString()
	_, err = b.ChargeFee(b.ctx, other)
	b.wants("another tenant", err, dom.ErrNotFound)
	b.ledgerDown = true
	if _, err = b.ChargeFee(b.ctx, event(s.ID, "a1")); err == nil {
		t.Fatal("charged without evidence")
	}
	b.ledgerDown = false
	first, err := b.ChargeFee(b.ctx, event(s.ID, "a1"))
	b.must(err)
	again, err := b.ChargeFee(b.ctx, event(s.ID, "a1"))
	b.must(err)
	if !first.Charged || first.Fee.Amount != 500 || again.Fee.ID != first.Fee.ID {
		t.Fatalf("once per event: %+v, %+v", first.Fee, again.Fee)
	}
	dropped, err := b.ChargeFee(b.ctx, event(s.ID, "a2"))
	b.must(err)
	_, err = b.WaiveFee(b.ctx, b.tenant, dropped.Fee.ID, "goodwill", "clerk")
	b.must(err)

	quotes, err := b.FeeQuotes(b.ctx, b.tenant, b.brand, s.ProductID, "US-NY")
	b.must(err)
	elsewhere, err := b.FeeQuotes(b.ctx, b.tenant, b.brand, s.ProductID, "US-CA")
	b.must(err)
	if len(quotes) != 1 || quotes[0].Amount != 500 || len(elsewhere) != 0 {
		t.Fatalf("quotes: %+v, %+v", quotes, elsewhere)
	}

	// Suspended, the waiting fee stays off the bill; on again, it is on the next.
	_, err = b.MoveFeeRule(b.ctx, b.tenant, rule.ID, dom.FeeSuspended, "stop", "publisher")
	b.must(err)
	b.bill(2)
	b.subtotal(account, 2, 2000)
	_, err = b.MoveFeeRule(b.ctx, b.tenant, rule.ID, dom.FeePublished, "go on", "publisher")
	b.must(err)
	b.bill(3)
	b.subtotal(account, 3, 2500)
	inv := b.bill1(account, 3)
	if inv.TotalMinorUnits != 2750 {
		t.Fatalf("the fee's tax: %d", inv.TotalMinorUnits)
	}
	b.bill(4)
	b.subtotal(account, 4, 2000)
	_, err = b.WaiveFee(b.ctx, b.tenant, first.Fee.ID, "too late", "clerk")
	b.wants("waiving a billed fee", err, dom.ErrNotFound)

	// A refund rule gives back the plan, not the fee.
	b.policy(b.now.AddDate(0, 0, 1).Format(time.DateOnly), false, dom.RefundRule{Case: dom.CaseCancelled, Pays: dom.PaysFull})
	lines, err := b.billLines(b.ctx, b.tenant, inv.InvoiceID, "")
	b.must(err)
	if len(lines) != 1 || lines[0].AmountMinorUnits != 2200 {
		t.Fatalf("what a refund rule sees: %+v", lines)
	}
}

func TestDBLateFee(t *testing.T) {
	b := newBench(t, true)
	product, grace := b.product(2000), 5
	b.fee(dom.FeeLatePayment, dom.FeeTerms{ProductIDs: []string{product}, PercentBps: 1000, MaxMinorUnits: 1000, GraceDays: &grace})
	account := uuid.NewString()
	b.plan(product, account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)
	late := FeeEvent{TenantID: b.tenant, Type: dom.FeeLatePayment, InvoiceID: inv.InvoiceID, NoHold: true}
	b.now = time.Date(2027, 2, 6, 17, 0, 0, 0, time.UTC)
	early, err := b.ChargeFee(b.ctx, late)
	b.must(err)
	if early.Charged || early.Reason != dom.NoFeeNotLate {
		t.Fatalf("inside the grace days: %+v", early)
	}

	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), 1200, "USD", b.now))
	b.now = b.now.AddDate(0, 0, 1)
	issued := func(at time.Time) {
		t.Helper()
		_, err := b.pool.Exec(b.ctx, `UPDATE billing.invoices SET issued_at = $2 WHERE invoice_id = $1`, inv.InvoiceID, at)
		b.must(err)
	}
	// Dated the 1st but approved on the 3rd: the grace days run from the 3rd.
	issued(b.now.AddDate(0, 0, -4))
	early, err = b.ChargeFee(b.ctx, late)
	b.must(err)
	if early.Reason != dom.NoFeeNotLate {
		t.Fatalf("a bill issued late: %+v", early)
	}
	issued(b.now.AddDate(0, 0, -6))
	first, err := b.ChargeFee(b.ctx, late)
	b.must(err)
	b.now = b.now.AddDate(0, 0, 10)
	again, err := b.ChargeFee(b.ctx, late)
	b.must(err)
	if !first.Charged || first.Fee.Amount != 100 || first.Fee.Base != 1000 || again.Fee.ID != first.Fee.ID {
		t.Fatalf("once, on what is still owed: %+v, %+v", first.Fee, again.Fee)
	}

	// March carries the late fee; if March is late too, that fee is not counted.
	b.bill(3)
	b.subtotal(account, 3, 2100)
	march := b.bill1(account, 3)
	b.now = b.now.AddDate(0, 0, 9)
	late.InvoiceID = march.InvoiceID
	next, err := b.ChargeFee(b.ctx, late)
	b.must(err)
	if next.Fee == nil || next.Fee.Base != 2200 {
		t.Fatalf("a late fee on a late fee: %+v", next)
	}

	b.bill(4)
	april := b.bill1(account, 4)
	b.must(b.Settle(b.ctx, b.tenant, april.InvoiceID, uuid.NewString(), uuid.NewString(), april.TotalMinorUnits, "USD", b.now))
	b.now = b.now.AddDate(0, 0, 9)
	late.InvoiceID = april.InvoiceID
	paid, err := b.ChargeFee(b.ctx, late)
	b.must(err)
	if paid.Charged || paid.Reason != dom.NoFeeNothingOwed {
		t.Fatalf("a paid bill: %+v", paid)
	}
}
