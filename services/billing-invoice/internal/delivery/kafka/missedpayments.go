package kafka

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	dom "github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

const missedPaymentEvent = "dunning.missed_payment."

// Plans suspends, resumes or cancels the plans of a missed bill.
type Plans interface {
	MissedPayment(ctx context.Context, tenantID, invoiceID, outcome string, subscriptionIDs []string) error
}

// MissedPayments follows the missed-payment schedule: the carrier step is done
// when the event arrives, so billing only records it.
func MissedPayments(p Plans) Feed {
	return Feed{Topic: "dunning-events", Group: "billing-invoice-missed-payments", Alert: "MISSED_PAYMENT_NOT_APPLIED",
		Handle: func(ctx context.Context, value []byte) error { return handleMissedPayment(ctx, p, value) }, Final: final}
}

func handleMissedPayment(ctx context.Context, p Plans, value []byte) error {
	e, err := open(value)
	if err != nil {
		return err
	}
	outcome, known := strings.CutPrefix(strings.TrimSuffix(e.EventName, ".v1"), missedPaymentEvent)
	if !known || (outcome != dom.MissedSuspended && outcome != dom.MissedRestored && outcome != dom.MissedCancelled) {
		return nil
	}
	var m struct {
		InvoiceID string `json:"invoice_id"`
		Plans     []struct {
			SubscriptionID string `json:"subscription_id"`
		} `json:"plans"`
	}
	if err := json.Unmarshal(e.Payload, &m); err != nil {
		return dom.Invalid("the missed payment is not readable: %v", err)
	}
	if uuid.Validate(e.TenantID) != nil || uuid.Validate(m.InvoiceID) != nil || len(m.Plans) == 0 {
		return dom.Invalid("tenant_id, invoice_id and plans are required")
	}
	ids := make([]string, len(m.Plans))
	for i, plan := range m.Plans {
		if uuid.Validate(plan.SubscriptionID) != nil {
			return dom.Invalid("subscription_id must be a UUID")
		}
		ids[i] = plan.SubscriptionID
	}
	return p.MissedPayment(e.context(ctx), e.TenantID, m.InvoiceID, outcome, ids)
}
