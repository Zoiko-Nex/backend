// Package webhook is the inbound provider-webhook reconciliation usecase
// (platform-interface-control §5.2, §7). Providers notify Payments
// asynchronously of authorization, capture, settlement, and chargeback
// outcomes. Handlers are idempotent on the provider event id (dedup), append a
// WEBHOOK row to the payment_events log, and drive the matching state
// transition through the aggregate + outbox in one transaction.
//
// Note: webhooks NEVER re-call the provider — the notification IS the provider's
// word. The HTTP layer verifies the HMAC signature before this runs.
package webhook

import (
	"context"
	"fmt"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"

	"zoikonex/payments/internal/domain/outbox"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	pgstore "zoikonex/payments/internal/repository/postgres"
)

// Normalised webhook event types the adapter maps provider payloads into.
const (
	KindAuthorised = "AUTHORISED"
	KindCaptured   = "CAPTURED"
	KindFailed     = "FAILED"
	KindChargeback = "CHARGEBACK"
)

type Input struct {
	ProviderName      string
	ProviderEventID   string
	Kind              string
	ProviderPaymentID string
	AmountMinor       int64
	CurrencyCode      string
	RawData           map[string]any
	CorrelationID     string
}

// Result reports what reconciliation did, so the handler can answer the provider.
type Result struct {
	Duplicate       bool   `json:"duplicate"`
	PaymentIntentID string `json:"payment_intent_id,omitempty"`
	NewStatus       string `json:"new_status,omitempty"`
	Applied         string `json:"applied"`
}

type WebhookUsecase interface {
	Process(ctx context.Context, tenantID string, in Input) (*Result, error)
}

type webhookUsecase struct {
	paymentRepo paymentDomain.Repository
	outbox      outbox.Repository
	txManager   pgstore.TxManager
	evidence    evidenceclient.Client
}

func NewWebhookUsecase(paymentRepo paymentDomain.Repository, outboxRepo outbox.Repository, txManager pgstore.TxManager, evidence evidenceclient.Client) WebhookUsecase {
	return &webhookUsecase{paymentRepo: paymentRepo, outbox: outboxRepo, txManager: txManager, evidence: evidence}
}

func (uc *webhookUsecase) Process(ctx context.Context, tenantID string, in Input) (*Result, error) {
	// 1. Idempotency: dedup by provider event id.
	if seen, err := uc.paymentRepo.ProviderEventSeen(ctx, tenantID, in.ProviderEventID); err != nil {
		return nil, err
	} else if seen {
		return &Result{Duplicate: true, Applied: "none"}, nil
	}

	// 2. Resolve the payment intent this webhook refers to.
	pi, err := uc.paymentRepo.FindByProviderPaymentID(ctx, tenantID, in.ProviderName, in.ProviderPaymentID)
	if err != nil {
		return nil, err
	}
	if pi == nil {
		return nil, paymentDomain.ErrNotFound
	}

	now := time.Now().UTC()
	from := pi.Status
	applied := "recorded"
	integrationEvent := ""

	switch in.Kind {
	case KindAuthorised:
		if pi.Status == paymentDomain.StatusCreated {
			if err := pi.Authorise(in.ProviderPaymentID, now); err != nil {
				return nil, err
			}
			applied = "authorised"
			integrationEvent = paymentDomain.EventAuthorised
		}
	case KindCaptured:
		if pi.Status == paymentDomain.StatusAuthorised {
			if err := pi.Capture(in.ProviderPaymentID, now); err != nil {
				return nil, err
			}
			// A capture confirmed via webhook is money movement and must be
			// evidenced for real (ZN-ADR-012), exactly like the synchronous
			// capture path — never a fabricated ev_sim_ id. Append runs before
			// the DB transaction because it is an out-of-process call.
			evidenceID, err := evidenceclient.Record(ctx, uc.evidence, &evidenceclient.AppendRequest{
				TenantID:            pi.TenantID,
				BrandID:             pi.BrandID,
				AggregateType:       "PaymentIntent",
				AggregateID:         pi.ID,
				ProducerService:     "payments",
				OccurredAt:          now,
				JurisdictionCode:    pi.JurisdictionCode,
				DataResidencyRegion: pi.DataResidencyRegion,
				Payload:             pi,
			})
			if err != nil {
				return nil, fmt.Errorf("payments: webhook capture append evidence failed: %w", err)
			}
			pi.EvidenceID = evidenceID
			applied = "captured"
			integrationEvent = paymentDomain.EventCaptureSucceeded
		}
	case KindFailed:
		if pi.Status == paymentDomain.StatusCreated || pi.Status == paymentDomain.StatusAuthorised {
			if err := pi.Fail("provider webhook reported failure", now); err != nil {
				return nil, err
			}
			applied = "failed"
			integrationEvent = paymentDomain.EventPaymentFailed
		}
	case KindChargeback:
		// Chargeback is recorded here; the dispute lifecycle is owned by the
		// Dunning, Collections & Disputes domain (ownership map row 15).
		applied = "chargeback_recorded"
	}

	statusChanged := pi.Status != from

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// Always record the inbound webhook (this row is also the dedup key).
		wev := paymentDomain.NewTransitionEvent(pi, webhookEventType(in.Kind), from, in.AmountMinor)
		wev.ProviderEventID = in.ProviderEventID
		wev.ProviderEventData = in.RawData
		wev.CorrelationID = in.CorrelationID
		if err := uc.paymentRepo.AppendEvent(txCtx, wev); err != nil {
			return err
		}
		if statusChanged {
			if err := uc.paymentRepo.Update(txCtx, pi); err != nil {
				return err
			}
			if integrationEvent != "" {
				if err := uc.emit(txCtx, integrationEvent, pi); err != nil {
					return err
				}
			}
		}
		// A chargeback never changes intent status (CHARGEBACK is not a valid
		// state; disputes are owned by Dunning, Collections & Disputes — row 15),
		// but Payments must still notify downstream domains so they can open the
		// dispute / clawback workflow.
		if in.Kind == KindChargeback {
			if err := uc.emitChargeback(txCtx, pi, in); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &Result{
		PaymentIntentID: pi.ID,
		NewStatus:       pi.Status,
		Applied:         applied,
	}, nil
}

func webhookEventType(kind string) string {
	switch kind {
	case KindChargeback:
		return paymentDomain.EventChargeback
	default:
		return paymentDomain.EventWebhook
	}
}

func (uc *webhookUsecase) emit(ctx context.Context, eventName string, pi *paymentDomain.PaymentIntent) error {
	envelopeJSON, err := pgstore.WrapEvent(eventName, pi.TenantID, pi.CorrelationID, pi.Event())
	if err != nil {
		return err
	}
	return uc.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "payment_intent",
		AggregateID:   pi.ID,
		EventType:     eventName,
		PayloadJSON:   envelopeJSON,
	})
}

// chargebackEvent is the payload for payment.chargeback.recorded.v1. It is
// payload-complete (ai-build-contract §Event Rules) so Dunning/Finance/RA can
// act without a callback read.
type chargebackEvent struct {
	PaymentIntentID  string    `json:"payment_intent_id"`
	InvoiceID        string    `json:"invoice_id"` // empty when it did not pay a bill
	TenantID         string    `json:"tenant_id"`
	AccountID        string    `json:"account_id"`
	CustomerID       string    `json:"customer_id"`
	ProviderName     string    `json:"provider_name"`
	ProviderEventID  string    `json:"provider_event_id"`
	AmountMinorUnits int64     `json:"amount_minor_units"`
	CurrencyCode     string    `json:"currency_code"`
	PaymentStatus    string    `json:"payment_status"`
	Timestamp        time.Time `json:"timestamp"`
}

func (uc *webhookUsecase) emitChargeback(ctx context.Context, pi *paymentDomain.PaymentIntent, in Input) error {
	currency := in.CurrencyCode
	if currency == "" {
		currency = pi.CurrencyCode
	}
	payload := chargebackEvent{
		PaymentIntentID:  pi.ID,
		InvoiceID:        pi.InvoiceID,
		TenantID:         pi.TenantID,
		AccountID:        pi.AccountID,
		CustomerID:       pi.CustomerID,
		ProviderName:     pi.ProviderName,
		ProviderEventID:  in.ProviderEventID,
		AmountMinorUnits: in.AmountMinor,
		CurrencyCode:     currency,
		PaymentStatus:    pi.Status,
		Timestamp:        time.Now().UTC(),
	}
	envelopeJSON, err := pgstore.WrapEvent(paymentDomain.EventChargebackRecorded, pi.TenantID, in.CorrelationID, payload)
	if err != nil {
		return err
	}
	return uc.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "payment_intent",
		AggregateID:   pi.ID,
		EventType:     paymentDomain.EventChargebackRecorded,
		PayloadJSON:   envelopeJSON,
	})
}
