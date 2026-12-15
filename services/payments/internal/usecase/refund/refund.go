// Package refund is the refund usecase layer. A refund reverses a captured
// payment, fully or partially, without ever editing the original payment intent
// in place (ai-build-contract §10): the intent transitions to REFUNDED only
// when the full captured amount has been reversed.
package refund

import (
	"context"
	"errors"
	"crypto/rand"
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

func (uc *refundUsecase) CreateRefund(ctx context.Context, tenantID string, in CreateInput) (*domain.Refund, error) {
	if in.IdempotencyKey == "" {
		return nil, domain.ErrMissingIdempotacy
	}

	// Idempotent replay.
	if existing, err := uc.refundRepo.FindByIdempotencyKey(ctx, tenantID, in.IdempotencyKey); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}

	pi, err := uc.paymentRepo.GetByID(ctx, tenantID, in.PaymentIntentID)
	if err != nil {
		return nil, err
	}
	if pi == nil {
		return nil, paymentDomain.ErrNotFound
	}
	// Only a captured (or settled) payment can be refunded.
	if pi.Status != paymentDomain.StatusCaptured && pi.Status != paymentDomain.StatusSettled {
		return nil, paymentDomain.ErrIllegalTransition
	}
	if in.CurrencyCode != "" && in.CurrencyCode != pi.CurrencyCode {
		return nil, paymentDomain.ErrCurrencyMismatch
	}

	// Guard against over-refunding (exact integer math, ZN-ADR-011).
	already, err := uc.refundRepo.SumRefundedMinor(ctx, tenantID, pi.ID)
	if err != nil {
		return nil, err
	}
	if already+in.RefundAmountMinor > pi.AmountMinorUnits {
		return nil, paymentDomain.ErrAmountExceeds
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
		return nil, err
	}

	// Call the provider via the adapter boundary, then settle the refund state.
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
		return nil, gatewayError(err)
	}

	now := time.Now().UTC()
	fullyRefunded := false
	rf.Simulated = res.Simulated
	switch {
	case res.Pending:
		_ = rf.MarkProcessing(res.ProviderRefundID)
	case res.Accepted:
		_ = rf.MarkCompleted(res.ProviderRefundID, now)
		evResp, err := uc.evidence.Append(ctx, &evidenceclient.AppendRequest{
			TenantID:            rf.TenantID,
			AggregateType:       "Refund",
			AggregateID:         rf.ID,
			ProducerService:     "payments",
			OccurredAt:          time.Now().UTC(),
			DataResidencyRegion: rf.DataResidencyRegion,
			Payload:             rf,
		})
		if err != nil {
			return nil, fmt.Errorf("payments: refund append evidence failed: %w", err)
		}
		rf.EvidenceID = evResp.EvidenceID
		fullyRefunded = already+rf.RefundAmountMinor == pi.AmountMinorUnits
	default:
		_ = rf.MarkFailed(res.FailureReason)
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.refundRepo.Create(txCtx, rf); err != nil {
			return err
		}
		// Append the REFUND event onto the payment intent's audit log.
		ev := paymentDomain.NewTransitionEvent(pi, paymentDomain.EventRefund, pi.Status, rf.RefundAmountMinor)
		ev.EvidenceID = rf.EvidenceID
		ev.ProviderEventID = rf.ProviderRefundID
		if err := uc.paymentRepo.AppendEvent(txCtx, ev); err != nil {
			return err
		}
		// Full reversal flips the intent to REFUNDED under optimistic locking.
		if fullyRefunded {
			if err := pi.MarkRefunded(now); err != nil {
				return err
			}
			if err := uc.paymentRepo.Update(txCtx, pi); err != nil {
				return err
			}
		}
		// Integration event (payload-complete).
		if rf.Status == domain.StatusCompleted || rf.Status == domain.StatusProcessing {
			return uc.emit(txCtx, rf, pi.AccountID, pi.CustomerID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rf, nil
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
	RefundID          string    `json:"refund_id"`
	PaymentIntentID   string    `json:"payment_intent_id"`
	TenantID          string    `json:"tenant_id"`
	AccountID         string    `json:"account_id"`
	CustomerID        string    `json:"customer_id"`
	RefundAmountMinor int64     `json:"refund_amount_minor_units"`
	CurrencyCode      string    `json:"currency_code"`
	ReasonCode        string    `json:"reason_code"`
	Status            string    `json:"status"`
	ProviderRefundID  string    `json:"provider_refund_id,omitempty"`
	Simulated         bool      `json:"simulated"`
	Timestamp         time.Time `json:"timestamp"`
}

func (uc *refundUsecase) emit(ctx context.Context, rf *domain.Refund, accountID, customerID string) error {
	payload := refundEvent{
		RefundID:          rf.ID,
		PaymentIntentID:   rf.PaymentIntentID,
		TenantID:          rf.TenantID,
		AccountID:         accountID,
		CustomerID:        customerID,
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

// gatewayError keeps "no gateway configured" distinct from a provider outage:
// the first is a configuration refusal, the second is retryable.
func gatewayError(err error) error {
	if errors.Is(err, provider.ErrGatewayNotConfigured) {
		return err
	}
	return fmt.Errorf("%w: %v", provider.ErrProviderUnavailable, err)
}
