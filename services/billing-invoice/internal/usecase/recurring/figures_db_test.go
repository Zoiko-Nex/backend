package recurring

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

func TestDBFiguresMatchTheBills(t *testing.T) {
	b := newBench(t, true)
	paid, unpaid := uuid.NewString(), uuid.NewString()
	product := b.product(2000)
	b.plan(product, paid, uuid.NewString())
	b.plan(product, unpaid, uuid.NewString())
	b.bill(2)
	first, second := b.bill1(paid, 2), b.bill1(unpaid, 2)
	b.now = time.Now().UTC() // bills are stamped with the real time they are issued
	b.pay(first)
	cn := b.now.Format("2006-01")
	b.must(b.Tx.WithinTransaction(b.ctx, func(ctx context.Context) error {
		_, err := b.credit(ctx, second, "CN-1", "REFUND_OTHER", "", "ev", 500, true)
		return err
	}))
	second = b.bill1(unpaid, 2)

	f, err := b.Figures(b.ctx, b.tenant, b.brand, cn, cn)
	b.must(err)
	if len(f.Months) != 1 || len(f.Now) != 1 {
		t.Fatalf("%+v", f)
	}
	credited := f.Months[0].Credited
	want := dom.MonthFigures{Month: cn, Currency: "USD", Bills: 2, Billed: first.TotalMinorUnits + second.TotalMinorUnits,
		Tax: first.TaxAmountMinorUnits + second.TaxAmountMinorUnits, Credited: credited, Paid: first.TotalMinorUnits}
	if f.Months[0] != want || credited < 500 {
		t.Errorf("month %+v, want %+v", f.Months[0], want)
	}
	if n := f.Now[0]; n.Outstanding != second.TotalMinorUnits-credited || n.UnpaidBills != 1 || n.Plans != 2 || n.Monthly != 4000 {
		t.Errorf("now %+v", n)
	}
	for name, who := range map[string][2]string{"another tenant": {uuid.NewString(), b.brand}, "another brand": {b.tenant, uuid.NewString()}} {
		f, err := b.Figures(b.ctx, who[0], who[1], cn, cn)
		if b.must(err); len(f.Months)+len(f.Now) != 0 {
			t.Errorf("%s sees %+v", name, f)
		}
	}
	_, err = b.Figures(b.ctx, b.tenant, b.brand, "2026-12", "2026-11")
	b.wants("months the wrong way round", err, dom.ErrInvalid)
}
