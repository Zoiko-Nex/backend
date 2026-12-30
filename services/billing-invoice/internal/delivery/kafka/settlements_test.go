package kafka

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type settler struct {
	got string
	err error
}

func (s *settler) Settle(_ context.Context, tenant, invoice, id, _ string, amount int64, currency string, _ time.Time) error {
	s.got = fmt.Sprintf("%s %s %s %d %s", tenant[:2], invoice[:2], id, amount, currency)
	return s.err
}

func TestHandle(t *testing.T) {
	const tenant, invoice = "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000002"
	event := func(name, invoice, extra string) string {
		return fmt.Sprintf(`{"event_name":%q,"tenant_id":%q,"payload":{"settlement_id":"s1","invoice_id":%q,"gross_amount_minor_units":999,
			"invoice_amount_minor_units":2200,"invoice_currency_code":"USD","settled_at":"2027-02-03T00:00:00Z"%s}}`, name, tenant, invoice, extra)
	}
	for name, c := range map[string]struct {
		value, want string
		err         error
	}{
		"settled":                  {event(settlementEvent, invoice, ""), "10 20 s1 2200 USD", nil},
		"a failed payment":         {event("payment.payment.failed.v1", invoice, ""), "", nil},
		"not for an invoice":       {event(settlementEvent, "", ""), "", nil},
		"simulated money":          {event(settlementEvent, invoice, `,"simulated":true`), "", nil},
		"an invoice id that isn't": {event(settlementEvent, "x", ""), "", dom.ErrInvalid},
		"not JSON":                 {"x", "", dom.ErrInvalid},
	} {
		s := &settler{}
		if err := Handle(context.Background(), s, []byte(c.value)); !errors.Is(err, c.err) || s.got != c.want {
			t.Errorf("%s: %q, %v", name, s.got, err)
		}
	}
	down := errors.New("database down")
	if err := Handle(context.Background(), &settler{err: down}, []byte(event(settlementEvent, invoice, ""))); !errors.Is(err, down) || final(err) {
		t.Errorf("a temporary fault must be tried again: %v", err)
	}
	if !final(fmt.Errorf("x: %w", dom.ErrNotFound)) {
		t.Error("an unknown invoice can never be recorded")
	}
}
