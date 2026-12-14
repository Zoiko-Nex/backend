package payment

import "time"

// ─── Append-only payment event log (payments.payment_events, Class A) ────────
//
// Every state transition and every inbound webhook records one PaymentEvent.
// This is the in-domain audit log; it is distinct from the transactional outbox
// (which carries the Kafka integration events).

// Event-type constants — mirror the migration's payment_events.event_type values.
const (
	EventCreated       = "CREATED"
	EventAuthorisation = "AUTHORISATION"
	EventCapture       = "CAPTURE"
	EventSettlement    = "SETTLEMENT"
	EventRefund        = "REFUND"
	EventChargeback    = "CHARGEBACK"
	EventVoid          = "VOID"
	EventFailure       = "FAILURE"
	EventWebhook       = "WEBHOOK"
)

// PaymentEvent is one immutable row in payments.payment_events.
type PaymentEvent struct {
	EventID             string         `json:"event_id"`
	PaymentIntentID     string         `json:"payment_intent_id"`
	TenantID            string         `json:"tenant_id"`
	DataResidencyRegion string         `json:"data_residency_region"`
	EventType           string         `json:"event_type"`
	FromStatus          string         `json:"from_status,omitempty"`
	ToStatus            string         `json:"to_status,omitempty"`
	ProviderEventID     string         `json:"provider_event_id,omitempty"`
	ProviderEventData   map[string]any `json:"provider_event_data,omitempty"`
	EventAmountMinor    int64          `json:"event_amount_minor_units,omitempty"`
	CurrencyCode        string         `json:"currency_code,omitempty"`
	EvidenceID          string         `json:"evidence_id,omitempty"`
	CorrelationID       string         `json:"correlation_id,omitempty"`
	OccurredAt          time.Time      `json:"occurred_at"`
}

// NewTransitionEvent builds a PaymentEvent describing a state transition.
func NewTransitionEvent(pi *PaymentIntent, eventType, fromStatus string, amountMinor int64) *PaymentEvent {
	return &PaymentEvent{
		PaymentIntentID:     pi.ID,
		TenantID:            pi.TenantID,
		DataResidencyRegion: pi.DataResidencyRegion,
		EventType:           eventType,
		FromStatus:          fromStatus,
		ToStatus:            pi.Status,
		ProviderEventID:     pi.ProviderPaymentID,
		EventAmountMinor:    amountMinor,
		CurrencyCode:        pi.CurrencyCode,
		CorrelationID:       pi.CorrelationID,
		OccurredAt:          time.Now().UTC(),
	}
}

// ─── Integration events (Kafka, via outbox) ──────────────────────────────────
//
// Names follow domain.entity.action.v1 (platform-interface-control §6.1).
// Integration events are payload-complete so consumers need no callback reads.

const (
	EventIntentCreated      = "payment.intent.created.v1"
	EventAuthorised         = "payment.authorisation.succeeded.v1"
	EventCaptureSucceeded   = "payment.capture.succeeded.v1"
	EventPaymentFailed      = "payment.payment.failed.v1"
	EventPaymentVoided      = "payment.intent.voided.v1"
	EventSettlementRecorded = "payment.settlement.recorded.v1"
	EventRefundCompleted    = "payment.refund.completed.v1"
	EventChargebackRecorded = "payment.chargeback.recorded.v1"
)

// IntentEvent is the payload carried on payment intent lifecycle events.
type IntentEvent struct {
	PaymentIntentID  string    `json:"payment_intent_id"`
	TenantID         string    `json:"tenant_id"`
	BrandID          string    `json:"brand_id,omitempty"`
	InvoiceID        string    `json:"invoice_id,omitempty"`
	AccountID        string    `json:"account_id"`
	CustomerID       string    `json:"customer_id"`
	PaymentRail      string    `json:"payment_rail"`
	ProviderName     string    `json:"provider_name"`
	Status           string    `json:"status"`
	AmountMinorUnits int64     `json:"amount_minor_units"`
	CurrencyCode     string    `json:"currency_code"`
	ProviderPayment  string    `json:"provider_payment_id,omitempty"`
	FailureReason    string    `json:"failure_reason,omitempty"`
	Simulated        bool      `json:"simulated"`
	Timestamp        time.Time `json:"timestamp"`
}

// Event returns the integration payload describing the intent's current state.
func (pi *PaymentIntent) Event() *IntentEvent {
	return &IntentEvent{
		PaymentIntentID:  pi.ID,
		TenantID:         pi.TenantID,
		BrandID:          pi.BrandID,
		InvoiceID:        pi.InvoiceID,
		AccountID:        pi.AccountID,
		CustomerID:       pi.CustomerID,
		PaymentRail:      pi.PaymentRail,
		ProviderName:     pi.ProviderName,
		Status:           pi.Status,
		AmountMinorUnits: pi.AmountMinorUnits,
		CurrencyCode:     pi.CurrencyCode,
		ProviderPayment:  pi.ProviderPaymentID,
		FailureReason:    pi.FailureReason,
		Simulated:        pi.Simulated,
		Timestamp:        pi.UpdatedAt,
	}
}
