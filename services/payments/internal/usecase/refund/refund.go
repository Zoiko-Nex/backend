// Package refund is the refund usecase layer. A refund reverses a captured
// payment, fully or partially, without ever editing the original payment intent
// in place (ai-build-contract §10): the intent transitions to REFUNDED only
// when the full captured amount has been reversed.
package refund

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"zoikonex/payments/internal/domain/outbox"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	domain "zoikonex/payments/internal/domain/refund"
	pgstore "zoikonex/payments/internal/repository/postgres"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

type CreateInput struct {
	PaymentIntentID   string
	RefundAmountMinor int64
	CurrencyCode      string
	ReasonCode        string
	ReasonDescription string
	IdempotencyKey    string
	CorrelationID     string
	// BillInvoiceID is set only by billing-invoice, for a refund it approved.
	BillInvoiceID string
}

type RefundUsecase interface {
	CreateRefund(ctx context.Context, tenantID string, in CreateInput) (*domain.Refund, error)
	GetRefund(ctx context.Context, tenantID, refundID string) (*domain.Refund, error)
	ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]domain.Refund, error)
}

type refundUsecase struct {
	refundRepo  domain.Repository
	paymentRepo paymentDomain.Repository
	outbox      outbox.Repository
	gateway     provider.Gateway
	txManager   pgstore.TxManager
	evidence    evidenceclient.Client
}

func NewRefundUsecase(refundRepo domain.Repository, paymentRepo paymentDomain.Repository, outboxRepo outbox.Repository, gateway provider.Gateway, txManager pgstore.TxManager, evidence evidenceclient.Client) RefundUsecase {
	return &refundUsecase{
		refundRepo:  refundRepo,
		paymentRepo: paymentRepo,
		outbox:      outboxRepo,
		gateway:     gateway,
		txManager:   txManager,
		evidence:    evidence,
	}
}

// CreateRefund refunds a captured payment, once per idempotency key.
//
// It runs in three steps so concurrent requests cannot over-refund or refund
// twice, and a provider outcome is never lost:
//
//  1. reserve — in one transaction, lock the payment intent's row, re-check the
//     idempotency key, check the remaining refundable amount (pending
//     reservations included) and record the refund as PENDING. Requests for the
//     same payment are decided one at a time behind the row lock, and the unique
//     (tenant, idempotency key) index admits one refund per key. With no
//     provider connected the request is refused here and nothing is written.
//  2. dispatch — holding the refund's dispatch lock, so no two requests send
//     it at once, call the provider with the refund's id and idempotency key.
//  3. settle — in a second transaction, move the reservation out of PENDING
//     exactly once and record the payment event, the full-refund transition and
//     the integration event.
//
// A provider error may hide a refund the provider made, so the reservation
// stays PENDING and keeps its amount reserved. A retry with the same key resumes it under the same provider
// idempotency key instead of creating a second refund.
func (uc *refundUsecase) CreateRefund(ctx context.Context, tenantID string, in CreateInput) (*domain.Refund, error) {
	if in.IdempotencyKey == "" {
		return nil, domain.ErrMissingIdempotacy
	}
	rf, err := uc.reserve(ctx, tenantID, in)
	if err != nil {
		return nil, err
	}
	if rf.Status != domain.StatusPending {
		// Idempotent replay of a refund whose outcome is recorded.
		return rf, nil
	}
	return uc.dispatch(ctx, tenantID, rf)
}

// reserve records the refund as PENDING, or returns the refund already recorded
// under the idempotency key.
func (uc *refundUsecase) reserve(ctx context.Context, tenantID string, in CreateInput) (*domain.Refund, error) {
	var out *domain.Refund
	err := uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		pi, err := uc.paymentRepo.GetByIDForUpdate(txCtx, tenantID, in.PaymentIntentID)
		if err != nil {
			return err
		}
		// Checked under the lock: a concurrent request with this key for this
		// payment has committed its reservation by the time the lock is ours.
		existing, err := uc.refundRepo.FindByIdempotencyKey(txCtx, tenantID, in.IdempotencyKey)
		if err != nil {
			return err
		}
		if existing != nil {
			out = existing
			return nil
		}
		if pi == nil {
			return paymentDomain.ErrNotFound
		}
		if in.BillInvoiceID == "" && pi.InvoiceID != "" {
			return domain.ErrBillPayment
		}
		if in.BillInvoiceID != pi.InvoiceID {
			return domain.ErrNotThisBill
		}
		// Only a captured (or settled) payment can be refunded.
		if pi.Status != paymentDomain.StatusCaptured && pi.Status != paymentDomain.StatusSettled {
			return paymentDomain.ErrIllegalTransition
		}
		if in.CurrencyCode != "" && in.CurrencyCode != pi.CurrencyCode {
			return paymentDomain.ErrCurrencyMismatch
		}
		// Guard against over-refunding (exact integer math, ZN-ADR-011). Every
		// refund not FAILED counts, reservations awaiting the provider included.
		already, err := uc.refundRepo.SumRefundedMinor(txCtx, tenantID, pi.ID)
		if err != nil {
			return err
		}
		if already+in.RefundAmountMinor > pi.AmountMinorUnits {
			return paymentDomain.ErrAmountExceeds
		}
		// Refused before anything is written when no provider is connected, in
		// the same place the provider call used to refuse it: nothing is stored,
		// and a retry with this key works once a provider is configured.
		if a, ok := uc.gateway.(provider.Availability); ok && !a.Configured() {
			return provider.ErrGatewayNotConfigured
		}
		rf, err := domain.New(domain.NewRefundParams{
			ID:                  generateUUID(),
			PaymentIntentID:     pi.ID,
			TenantID:            tenantID,
			DataResidencyRegion: pi.DataResidencyRegion,
			RefundAmountMinor:   in.RefundAmountMinor,
			CurrencyCode:        pi.CurrencyCode,
			ReasonCode:          in.ReasonCode,
			ReasonDescription:   in.ReasonDescription,
			IdempotencyKey:      in.IdempotencyKey,
			CorrelationID:       in.CorrelationID,
		})
		if err != nil {
			return err
		}
		if err := uc.refundRepo.Create(txCtx, rf); err != nil {
			return err
		}
		out = rf
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// dispatch asks the provider for a PENDING refund and settles the answer.
//
// Only one request at a time, across replicas, may send a given refund: the
// rest get ErrRefundInProgress and retry. The holder re-reads the refund after
// taking the lock, so a request that saw it PENDING before another request
// settled it returns the recorded outcome instead of sending it again.
func (uc *refundUsecase) dispatch(ctx context.Context, tenantID string, rf *domain.Refund) (*domain.Refund, error) {
	unlock, ok, err := uc.refundRepo.TryLockDispatch(ctx, tenantID, rf.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.ErrRefundInProgress
	}
	defer unlock()

	current, err := uc.refundRepo.GetByID(ctx, tenantID, rf.ID)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, domain.ErrNotFound
	}
	if current.Status != domain.StatusPending {
		return current, nil
	}
	rf = current

	pi, err := uc.paymentRepo.GetByID(ctx, tenantID, rf.PaymentIntentID)
	if err != nil {
		return nil, err
	}
	if pi == nil {
		return nil, paymentDomain.ErrNotFound
	}

	res, err := uc.gateway.Refund(ctx, provider.RefundRequest{
		PaymentIntentID:   pi.ID,
		RefundID:          rf.ID,
		ProviderName:      pi.ProviderName,
		ProviderPaymentID: pi.ProviderPaymentID,
		AmountMinorUnits:  rf.RefundAmountMinor,
		CurrencyCode:      rf.CurrencyCode,
		ReasonCode:        rf.ReasonCode,
		IdempotencyKey:    rf.IdempotencyKey,
		CorrelationID:     rf.CorrelationID,
	})
	if err != nil {
		if errors.Is(err, provider.ErrGatewayNotConfigured) {
			// The provider was removed after this reservation was made. An
			// earlier attempt may have reached it, so the reservation is not
			// marked failed: it stays PENDING and resumes once one is back.
			return nil, err
		}
		// The provider may have made the refund. The reservation stays PENDING
		// and a retry with this key resumes it under the same provider key.
		return nil, gatewayError(err)
	}

	now := time.Now().UTC()
	switch {
	case res.Pending:
		return uc.settle(ctx, tenantID, rf.ID, func(r *domain.Refund) error {
			r.Simulated = res.Simulated
			return r.MarkProcessing(res.ProviderRefundID)
		})
	case res.Accepted:
		// Evidence first, as before; if it cannot be written the reservation
		// stays PENDING and a retry completes it.
		completed := *rf
		completed.Simulated = res.Simulated
		if err := completed.MarkCompleted(res.ProviderRefundID, now); err != nil {
			return nil, err
		}
		evidenceID, err := evidenceclient.Record(ctx, uc.evidence, &evidenceclient.AppendRequest{
			TenantID:            completed.TenantID,
			AggregateType:       "Refund",
			AggregateID:         completed.ID,
			ProducerService:     "payments",
			OccurredAt:          time.Now().UTC(),
			DataResidencyRegion: completed.DataResidencyRegion,
			Payload:             &completed,
		})
		if err != nil {
			return nil, fmt.Errorf("payments: refund append evidence failed: %w", err)
		}
		return uc.settle(ctx, tenantID, rf.ID, func(r *domain.Refund) error {
			r.Simulated = res.Simulated
			if err := r.MarkCompleted(res.ProviderRefundID, now); err != nil {
				return err
			}
			r.EvidenceID = evidenceID
			return nil
		})
	case res.FailureReason == "":
		// Neither accepted, pending nor declined with a reason: the outcome is
		// unknown, so it is not recorded as FAILED (which would release the
		// reserved amount). The reservation stays PENDING and a retry with this
		// key asks again under the same provider key.
		return nil, gatewayError(errAmbiguousRefundResult)
	default:
		return uc.settle(ctx, tenantID, rf.ID, func(r *domain.Refund) error {
			r.Simulated = res.Simulated
			return r.MarkFailed(res.FailureReason)
		})
	}
}

// settle moves a PENDING refund to its outcome, once. Locks are taken in the
// order reserve takes them (intent, then refund). A refund no longer PENDING
// was settled by a concurrent retry and is returned as it stands.
func (uc *refundUsecase) settle(ctx context.Context, tenantID, refundID string, apply func(*domain.Refund) error) (*domain.Refund, error) {
	var out *domain.Refund
	err := uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		current, err := uc.refundRepo.GetByID(txCtx, tenantID, refundID)
		if err != nil {
			return err
		}
		if current == nil {
			return domain.ErrNotFound
		}
		pi, err := uc.paymentRepo.GetByIDForUpdate(txCtx, tenantID, current.PaymentIntentID)
		if err != nil {
			return err
		}
		if pi == nil {
			return paymentDomain.ErrNotFound
		}
		rf, err := uc.refundRepo.GetByIDForUpdate(txCtx, tenantID, refundID)
		if err != nil {
			return err
		}
		if rf == nil {
			return domain.ErrNotFound
		}
		if rf.Status != domain.StatusPending {
			out = rf
			return nil
		}
		if err := apply(rf); err != nil {
			return err
		}
		if err := uc.refundRepo.Update(txCtx, rf); err != nil {
			return err
		}
		out = rf
		// Append the REFUND event onto the payment intent's audit log.
		ev := paymentDomain.NewTransitionEvent(pi, paymentDomain.EventRefund, pi.Status, rf.RefundAmountMinor)
		ev.EvidenceID = rf.EvidenceID
		ev.ProviderEventID = rf.ProviderRefundID
		if err := uc.paymentRepo.AppendEvent(txCtx, ev); err != nil {
			return err
		}
		// Full reversal flips the intent to REFUNDED under optimistic locking.
		if rf.Status == domain.StatusCompleted {
			settled, err := uc.refundRepo.SumSettledMinor(txCtx, tenantID, pi.ID)
			if err != nil {
				return err
			}
			if settled == pi.AmountMinorUnits {
				if err := pi.MarkRefunded(time.Now().UTC()); err != nil {
					return err
				}
				if err := uc.paymentRepo.Update(txCtx, pi); err != nil {
					return err
				}
			}
		}
		// Integration event (payload-complete).
		if rf.Status == domain.StatusCompleted || rf.Status == domain.StatusProcessing {
			return uc.emit(txCtx, rf, pi)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (uc *refundUsecase) GetRefund(ctx context.Context, tenantID, refundID string) (*domain.Refund, error) {
	rf, err := uc.refundRepo.GetByID(ctx, tenantID, refundID)
	if err != nil {
		return nil, err
	}
	if rf == nil {
		return nil, domain.ErrNotFound
	}
	return rf, nil
}

func (uc *refundUsecase) ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]domain.Refund, error) {
	return uc.refundRepo.ListByIntent(ctx, tenantID, paymentIntentID)
}

// refundEvent is the payload carried on payment.refund.completed.v1.
type refundEvent struct {
	RefundID          string `json:"refund_id"`
	PaymentIntentID   string `json:"payment_intent_id"`
	TenantID          string `json:"tenant_id"`
	AccountID         string `json:"account_id"`
	CustomerID        string `json:"customer_id"`
	RefundAmountMinor int64  `json:"refund_amount_minor_units"`
	CurrencyCode      string `json:"currency_code"`
	ReasonCode        string `json:"reason_code"`
	Status            string `json:"status"`
	ProviderRefundID  string `json:"provider_refund_id,omitempty"`
	// Billing reads these to record the refund on the bill.
	InvoiceID      string    `json:"invoice_id,omitempty"`
	IdempotencyKey string    `json:"idempotency_key"`
	EvidenceID     string    `json:"evidence_id,omitempty"`
	Simulated      bool      `json:"simulated"`
	Timestamp      time.Time `json:"timestamp"`
}

func (uc *refundUsecase) emit(ctx context.Context, rf *domain.Refund, pi *paymentDomain.PaymentIntent) error {
	payload := refundEvent{
		RefundID:          rf.ID,
		PaymentIntentID:   rf.PaymentIntentID,
		TenantID:          rf.TenantID,
		AccountID:         pi.AccountID,
		CustomerID:        pi.CustomerID,
		InvoiceID:         pi.InvoiceID,
		IdempotencyKey:    rf.IdempotencyKey,
		EvidenceID:        rf.EvidenceID,
		RefundAmountMinor: rf.RefundAmountMinor,
		CurrencyCode:      rf.CurrencyCode,
		ReasonCode:        rf.ReasonCode,
		Status:            rf.Status,
		ProviderRefundID:  rf.ProviderRefundID,
		Simulated:         rf.Simulated,
		Timestamp:         time.Now().UTC(),
	}
	envelopeJSON, err := pgstore.WrapEvent(paymentDomain.EventRefundCompleted, rf.TenantID, rf.CorrelationID, payload)
	if err != nil {
		return err
	}
	return uc.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "refund",
		AggregateID:   rf.ID,
		EventType:     paymentDomain.EventRefundCompleted,
		PayloadJSON:   envelopeJSON,
	})
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// errAmbiguousRefundResult is a provider answer that neither accepts nor
// declines the refund.
var errAmbiguousRefundResult = errors.New("provider refund result is neither accepted, pending nor declined")

// gatewayError keeps "no gateway configured" distinct from a provider outage:
// the first is a configuration refusal, the second is retryable.
func gatewayError(err error) error {
	if errors.Is(err, provider.ErrGatewayNotConfigured) {
		return err
	}
	return fmt.Errorf("%w: %v", provider.ErrProviderUnavailable, err)
}
