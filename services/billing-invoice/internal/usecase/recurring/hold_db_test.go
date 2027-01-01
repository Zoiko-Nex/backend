package recurring

import (
	"testing"
	"time"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func TestDBInternalLinesAreHeldUntilReleased(t *testing.T) {
	b := newBench(t, true)
	product, group, outside := b.product(1500), uuid.NewString(), uuid.NewString()
	mark := func(line string, internal bool, minute int) {
		t.Helper()
		b.must(b.SetInternalLine(b.ctx, dom.InternalLine{TenantID: b.tenant, BrandID: b.brand, LineReference: line, Actor: "agent", Internal: internal,
			ChangedAt: b.now.Add(time.Duration(minute) * time.Minute)}))
	}
	read := func(id string) *dom.Subscription {
		t.Helper()
		s, _, err := b.Plan(b.ctx, b.tenant, id)
		b.must(err)
		return s
	}
	// Marked before the plan starts, and after it.
	early := uuid.NewString()
	mark(early, true, 1)
	first, err := b.StartPlan(b.ctx, Start{TenantID: b.tenant, BrandID: b.brand, AccountID: group, CustomerID: uuid.NewString(), LineReference: early,
		ProductID: product, PriceRuleID: uuid.NewString(), Actor: "agent"})
	b.must(err)
	second := b.plan(product, group, uuid.NewString())
	mark(second.LineReference, true, 1)
	customer := b.plan(product, outside, uuid.NewString())
	for _, id := range []string{first.ID, second.ID} {
		if s := read(id); !s.Internal || !s.BillingHold || s.HoldReason != dom.HoldInternal {
			t.Fatalf("not held: %+v", s)
		}
	}
	mark(second.LineReference, false, 0) // an older word, late
	if !read(second.ID).Internal {
		t.Error("an older word won")
	}

	trial, err := b.TrialBills(b.ctx, b.tenant, b.brand, "2027-02")
	b.must(err)
	if len(trial.Lines) != 2 || len(trial.Totals) != 1 || trial.Totals[0].NetMinorUnits != 3000 || trial.TaxIncluded {
		t.Errorf("trial bills %+v", trial)
	}
	if other, err := b.TrialBills(b.ctx, uuid.NewString(), b.brand, "2027-02"); err != nil || len(other.Lines) != 0 {
		t.Errorf("another tenant sees %+v %v", other, err)
	}
	if got, err := b.TrialBills(b.ctx, b.tenant, b.brand, "2026-12"); err != nil || len(got.Lines) != 0 {
		t.Errorf("before the plans began: %+v %v", got, err)
	}

	b.bill(2)
	if n := len(b.invoices(group)); n != 0 {
		t.Fatalf("%d bills for held lines", n)
	}
	if n := len(b.invoices(outside)); n != 1 {
		t.Fatalf("%d bills for the customer", n)
	}

	release := func(r Release) error {
		r.TenantID, r.ID, r.Actor = b.tenant, first.ID, "approver"
		_, err := b.ReleaseBilling(b.ctx, r)
		return err
	}
	for name, r := range map[string]Release{
		"no word on other billing": {Reason: "ok", FirstBillOn: "2027-03-01"},
		"both words":               {Reason: "ok", FirstBillOn: "2027-03-01", BilledElsewhereTo: "2027-01-31", NeverBilledElsewhere: true},
		"a day billed twice":       {Reason: "ok", FirstBillOn: "2027-03-01", BilledElsewhereTo: "2027-03-01"},
		"a month that began":       {Reason: "ok", FirstBillOn: "2027-02-01", NeverBilledElsewhere: true},
		"no first month":           {Reason: "ok", NeverBilledElsewhere: true},
		"no reason":                {FirstBillOn: "2027-03-01", NeverBilledElsewhere: true},
	} {
		b.wants(name, release(r), dom.ErrInvalid)
	}
	b.must(release(Release{Reason: "approved by Finance", FirstBillOn: "2027-03-01", BilledElsewhereTo: "2027-02-28"}))
	b.wants("twice", release(Release{Reason: "again", FirstBillOn: "2027-03-01", NeverBilledElsewhere: true}), dom.ErrConflict)

	b.bill(3)
	if got := b.invoices(group); len(got) != 1 || got[0].SubtotalMinorUnits != 1500 {
		t.Fatalf("after the release: %d bills", len(got))
	}

	// The group's own bill and plans are not customer figures.
	b.now = time.Now().UTC()
	month := b.now.Format("2006-01")
	f, err := b.Figures(b.ctx, b.tenant, b.brand, month, month)
	b.must(err)
	if len(f.Months) != 1 || f.Months[0].Bills != 2 || len(f.Now) != 1 || f.Now[0].Plans != 1 || f.Now[0].Monthly != 1500 || f.Now[0].UnpaidBills != 2 || f.InternalPlans != 2 {
		t.Errorf("figures %+v", f)
	}

	// One billed already is marked but not held; holding it is a person's choice.
	mark(customer.LineReference, true, 1)
	if s := read(customer.ID); !s.Internal || s.BillingHold {
		t.Errorf("billed plan: %+v", s)
	}
	_, err = b.HoldBilling(b.ctx, b.tenant, customer.ID, "asked by Finance", "agent")
	b.must(err)
	b.bill(4)
	if n := len(b.invoices(outside)); n != 2 {
		t.Errorf("%d bills after the hold, want 2", n)
	}
}
