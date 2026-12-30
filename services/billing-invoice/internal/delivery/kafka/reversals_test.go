package kafka

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type reverser struct{ got string }

func (r *reverser) ReversePayment(_ context.Context, tenant, invoice, payment, reference string, amount int64, currency string, at time.Time) error {
	r.got = fmt.Sprintf("%s %s %s %s %d %s %s", tenant[:2], invoice[:2], payment[:2], reference, amount, currency, at.Format(time.DateOnly))
	return nil
}

func TestHandleReversal(t *testing.T) {
	const good = `{"event_name":"payment.chargeback.recorded.v1","tenant_id":"10000000-0000-0000-0000-000000000001","payload":{` +
		`"payment_intent_id":"30000000-0000-0000-0000-000000000003","invoice_id":"20000000-0000-0000-0000-000000000002",` +
		`"provider_event_id":"evt","amount_minor_units":2200,"currency_code":"USD","timestamp":"2027-02-05T10:00:00Z"}}`
	for name, c := range map[string]struct {
		from, to, want string
		err            error
	}{
		"a bill payment":       {"", "", "10 20 30 evt 2200 USD 2027-02-05", nil},
		"not a bill":           {"20000000-0000-0000-0000-000000000002", "", "", nil},
		"another event":        {"chargeback.recorded", "capture.succeeded", "", nil},
		"does not say":         {`"invoice_id":"20000000-0000-0000-0000-000000000002",`, "", "", dom.ErrInvalid},
		"payment is not an id": {"30000000-0000-0000-0000-000000000003", "x", "", dom.ErrInvalid},
	} {
		r := &reverser{}
		if err := Reversals(r).Handle(context.Background(), []byte(strings.Replace(good, c.from, c.to, 1))); !errors.Is(err, c.err) || r.got != c.want {
			t.Errorf("%s: %q, %v", name, r.got, err)
		}
	}
}
