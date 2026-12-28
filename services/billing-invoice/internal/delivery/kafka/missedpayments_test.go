package kafka

import (
	"context"
	"errors"
	"fmt"
	"testing"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type plans struct{ got string }

func (p *plans) MissedPayment(_ context.Context, tenant, invoice, outcome string, ids []string) error {
	p.got = fmt.Sprintf("%s %s %s %d", tenant[:2], invoice[:2], outcome, len(ids))
	return nil
}

func TestHandleMissedPayment(t *testing.T) {
	const id = "10000000-0000-0000-0000-000000000001"
	event := func(name, plan string) string {
		return fmt.Sprintf(`{"event_name":%q,"tenant_id":%q,"payload":{"invoice_id":%q,"plans":[{"subscription_id":%q}]}}`, name, id, id, plan)
	}
	for name, c := range map[string]struct {
		value, want string
		err         error
	}{
		"suspended":         {event("dunning.missed_payment.suspended.v1", id), "10 10 suspended 1", nil},
		"restored":          {event("dunning.missed_payment.restored.v1", id), "10 10 restored 1", nil},
		"cancelled":         {event("dunning.missed_payment.cancelled.v1", id), "10 10 cancelled 1", nil},
		"only opened":       {event("dunning.missed_payment.opened.v1", id), "", nil},
		"a manual case":     {event("dunning.case.escalated.v1", id), "", nil},
		"a plan that isn't": {event("dunning.missed_payment.suspended.v1", "x"), "", dom.ErrInvalid},
		"no plans":          {`{"event_name":"dunning.missed_payment.suspended.v1","tenant_id":"` + id + `","payload":{"invoice_id":"` + id + `"}}`, "", dom.ErrInvalid},
	} {
		p := &plans{}
		if err := MissedPayments(p).Handle(context.Background(), []byte(c.value)); !errors.Is(err, c.err) || p.got != c.want {
			t.Errorf("%s: %q, %v", name, p.got, err)
		}
	}
}
