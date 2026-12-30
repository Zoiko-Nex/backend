package recurring

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func TestDBLineActions(t *testing.T) {
	b := newBench(t, true)
	product, other := b.product(2000), b.product(3000)
	s := b.plan(product, uuid.NewString(), uuid.NewString())
	action := func(kind string, minute int) dom.LineAction {
		return dom.LineAction{ID: uuid.NewString(), TenantID: b.tenant, BrandID: b.brand, SubscriptionID: s.ID, Kind: kind, Reason: "customer asked",
			Actor: "agent", FinishedAt: b.now.Add(time.Duration(minute) * time.Minute)}
	}
	check := func(step, status, plan string) {
		t.Helper()
		got, _, err := b.Plan(b.ctx, b.tenant, s.ID)
		b.must(err)
		if got.Status != status || got.ProductID != plan {
			t.Fatalf("%s: %s on %s", step, got.Status, got.ProductID)
		}
	}
	suspend := action(dom.LineSuspend, 1)
	b.must(b.ApplyLineAction(b.ctx, suspend))
	check("suspend", dom.SubSuspended, product)
	b.must(b.ApplyLineAction(b.ctx, action(dom.LineResume, 3)))
	check("resume", dom.SubActive, product)
	b.must(b.ApplyLineAction(b.ctx, suspend))
	check("the same event again", dom.SubActive, product)
	b.must(b.ApplyLineAction(b.ctx, action(dom.LineSuspend, 2)))
	check("an older one that came late", dom.SubActive, product)

	change := action(dom.LineChangePlan, 2)
	change.ProductID, change.PriceRuleID = other, b.prices[other].PriceRuleID
	b.must(b.ApplyLineAction(b.ctx, change))
	check("plan change", dom.SubActive, other)
	unpriced := action(dom.LineChangePlan, 4)
	unpriced.ProductID, unpriced.PriceRuleID = uuid.NewString(), uuid.NewString()
	if err := b.ApplyLineAction(b.ctx, unpriced); !errors.Is(err, dom.ErrPriceUnusable) {
		t.Fatalf("a plan without a price: %v", err)
	}

	b.must(b.MissedPayment(b.ctx, b.tenant, uuid.NewString(), dom.MissedSuspended, []string{s.ID}))
	b.must(b.ApplyLineAction(b.ctx, action(dom.LineResume, 5)))
	check("resume of an unpaid plan", dom.SubSuspended, other)
	b.must(b.ApplyLineAction(b.ctx, action(dom.LineTurnOff, 6)))
	check("turn off", dom.SubCancelled, other)
	b.must(b.ApplyLineAction(b.ctx, action(dom.LineTurnOff, 7)))

	stranger := action(dom.LineSuspend, 8)
	stranger.TenantID = uuid.NewString()
	if err := b.ApplyLineAction(b.ctx, stranger); !errors.Is(err, dom.ErrNotFound) {
		t.Fatalf("another tenant: %v", err)
	}
}

func TestDBLinePlan(t *testing.T) {
	b := newBench(t, true)
	product, next, account, customer := b.product(2000), b.product(3000), uuid.NewString(), uuid.NewString()
	s := b.plan(product, account, customer)
	second := b.plan(product, account, customer)
	refs := []string{"2065550100", s.LineReference}

	got, quote, err := b.LinePlan(b.ctx, b.tenant, customer, refs, next, b.prices[next].PriceRuleID)
	b.must(err)
	if got == nil || got.ID != s.ID || quote == nil || quote.MonthlyMinorUnits != 3000 || quote.From != "2027-02-01" || len(quote.OffersThatEnd) != 0 {
		t.Fatalf("%+v, %+v", got, quote)
	}
	if got, quote, err = b.LinePlan(b.ctx, b.tenant, customer, refs, "", ""); err != nil || got == nil || quote != nil {
		t.Fatalf("only the plan: %+v, %+v, %v", got, quote, err)
	}
	for name, c := range map[string][2]string{"another tenant": {uuid.NewString(), customer}, "another customer": {b.tenant, uuid.NewString()}} {
		if got, _, err = b.LinePlan(b.ctx, c[0], c[1], refs, "", ""); err != nil || got != nil {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if _, _, err = b.LinePlan(b.ctx, b.tenant, customer, append(refs, second.LineReference), "", ""); !errors.Is(err, dom.ErrConflict) {
		t.Errorf("two plans for one line: %v", err)
	}
	euro := b.prices[next]
	euro.CurrencyCode = "EUR"
	b.prices[next] = euro
	if _, _, err = b.LinePlan(b.ctx, b.tenant, customer, refs, next, "r"); !errors.Is(err, dom.ErrInvalid) {
		t.Errorf("another currency: %v", err)
	}
	_, err = b.Cancel(b.ctx, b.tenant, s.ID, "ended", "agent")
	b.must(err)
	if got, _, err = b.LinePlan(b.ctx, b.tenant, customer, refs, "", ""); err != nil || got != nil {
		t.Errorf("a cancelled plan: %+v, %v", got, err)
	}
}
