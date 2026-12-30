package recurring

import (
	"testing"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func (b *bench) unpaid(invoice, after string) []dom.UnpaidBill {
	b.t.Helper()
	list, err := b.UnpaidBills(b.ctx, b.tenant, b.brand, invoice, after)
	b.must(err)
	return list
}

func TestDBUnpaidBills(t *testing.T) {
	b := newBench(t, true)
	product, first, second := b.product(2000), uuid.NewString(), uuid.NewString()
	s := b.plan(product, first, uuid.NewString())
	b.plan(product, second, uuid.NewString())
	b.bill(2)
	all := b.unpaid("", "")
	if len(all) != 2 || all[0].InvoiceID >= all[1].InvoiceID {
		t.Fatalf("unpaid: %+v", all)
	}
	if next := b.unpaid("", all[0].InvoiceID); len(next) != 1 || next[0].InvoiceID != all[1].InvoiceID {
		t.Fatalf("next page: %+v", next)
	}
	inv := b.bill1(first, 2)
	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), 200, "USD", b.now))
	one := b.unpaid(inv.InvoiceID, "")
	if len(one) != 1 || one[0].Outstanding != 2000 || one[0].AccountID != first || one[0].DueDate == nil || one[0].IssuedAt.IsZero() ||
		len(one[0].Plans) != 1 || one[0].Plans[0] != (dom.BilledPlan{SubscriptionID: s.ID, LineReference: s.LineReference, PlanName: "Plan", Status: "ACTIVE"}) {
		t.Fatalf("part paid: %+v", one)
	}
	b.must(b.Settle(b.ctx, b.tenant, inv.InvoiceID, uuid.NewString(), uuid.NewString(), 2000, "USD", b.now))
	if one = b.unpaid(inv.InvoiceID, ""); len(one) != 0 {
		t.Fatalf("a paid bill is listed: %+v", one)
	}
	if other, err := b.UnpaidBills(b.ctx, uuid.NewString(), b.brand, "", ""); err != nil || len(other) != 0 {
		t.Fatalf("another tenant sees %d, %v", len(other), err)
	}
}

func TestDBMissedPaymentChangesPlans(t *testing.T) {
	b := newBench(t, true)
	product, account := b.product(2000), uuid.NewString()
	missed, byStaff := b.plan(product, account, uuid.NewString()), b.plan(product, account, uuid.NewString())
	b.bill(2)
	inv := b.bill1(account, 2)
	_, err := b.Suspend(b.ctx, b.tenant, byStaff.ID, "customer asked", "agent")
	b.must(err)
	apply := func(outcome, wantMissed, wantStaff string) {
		t.Helper()
		for range 2 { // the event may arrive twice
			b.must(b.MissedPayment(b.ctx, b.tenant, inv.InvoiceID, outcome, []string{missed.ID, byStaff.ID}))
		}
		for id, want := range map[string]string{missed.ID: wantMissed, byStaff.ID: wantStaff} {
			if s, _, err := b.Plan(b.ctx, b.tenant, id); err != nil || s.Status != want {
				t.Fatalf("after %s: %v %v, want %s", outcome, s, err, want)
			}
		}
	}
	apply(dom.MissedSuspended, dom.SubSuspended, dom.SubSuspended)
	for _, p := range b.unpaid(inv.InvoiceID, "")[0].Plans {
		if p.MissedPayment != (p.SubscriptionID == missed.ID) {
			t.Errorf("why plan %s is suspended is wrong", p.SubscriptionID)
		}
	}
	apply(dom.MissedRestored, dom.SubActive, dom.SubSuspended)
	apply(dom.MissedCancelled, dom.SubCancelled, dom.SubCancelled)
}
