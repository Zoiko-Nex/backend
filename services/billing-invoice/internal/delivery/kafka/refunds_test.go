package kafka

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

type refunder struct{ got string }

func (r *refunder) RefundPaid(_ context.Context, tenant, id, invoice string, amount int64, currency, evidence string) (*dom.BillRefund, error) {
	r.got = fmt.Sprintf("%s %s %s %d %s %s", tenant[:2], id[:2], invoice[:2], amount, currency, evidence)
	return nil, nil
}

func TestHandleRefund(t *testing.T) {
	const good = `{"event_name":"payment.refund.completed.v1","tenant_id":"10000000-0000-0000-0000-000000000001","payload":{` +
		`"invoice_id":"20000000-0000-0000-0000-000000000002","idempotency_key":"bill-refund:30000000-0000-0000-0000-000000000003",` +
		`"refund_amount_minor_units":2200,"currency_code":"USD","status":"COMPLETED","evidence_id":"ev","simulated":false}}`
	for name, c := range map[string]struct {
		from, to, want string
		err            error
	}{
		"a bill refund":      {"", "", "10 30 20 2200 USD ev", nil},
		"still working":      {`"COMPLETED"`, `"PROCESSING"`, "", nil},
		"simulated":          {`"simulated":false`, `"simulated":true`, "", nil},
		"not a bill":         {`"invoice_id":"20000000-0000-0000-0000-000000000002",`, "", "", nil},
		"another event":      {"refund.completed", "capture.succeeded", "", nil},
		"not from billing":   {"bill-refund:", "manual:", "", dom.ErrInvalid},
		"not a refund id":    {"30000000-0000-0000-0000-000000000003", "x", "", dom.ErrInvalid},
		"tenant is not a id": {"10000000-0000-0000-0000-000000000001", "x", "", dom.ErrInvalid},
	} {
		r := &refunder{}
		if err := Refunds(r).Handle(context.Background(), []byte(strings.Replace(good, c.from, c.to, 1))); !errors.Is(err, c.err) || r.got != c.want {
			t.Errorf("%s: %q, %v", name, r.got, err)
		}
	}
}
