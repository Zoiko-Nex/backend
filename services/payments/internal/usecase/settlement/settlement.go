// Package settlement is the settlement usecase layer. Recording a settlement is
// the point where Payments confirms funds cleared and hands the money trace to
// Finance Fabric & Ledger and Partner Settlement: it writes an immutable
// settlement record and transitions the intent CAPTURED → SETTLED.
package settlement

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"zoikonex/payments/internal/domain/outbox"
	paymentDomain "zoikonex/payments/internal/domain/payment"
	domain "zoikonex/payments/internal/domain/settlement"
	pgstore "zoikonex/payments/internal/repository/postgres"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

type RecordInput struct {
	PaymentIntentID   string
	ProviderName      string
	SettlementBatchID string
	SettlementFileRef string
	GrossAmountMinor  int64
	FeeAmountMinor    int64
	CurrencyCode      string
	SettledAt         *time.Time
	CorrelationID     string

	// FX snapshot — required when the settlement currency differs from the
	// payment intent's currency (ZN-ADR-011 §6). Rate is stored for audit only;
	// arithmetic stays in minor units.
	FXRateID        string
	FXRateSource    string
	FXRateValue     string
	FXRateTimestamp *time.Time
}

type SettlementUsecase interface {
	RecordSettlement(ctx context.Context, tenantID string, in RecordInput) (*domain.Settlement, error)
	GetSettlement(ctx context.Context, tenantID, settlementID string) (*domain.Settlement, error)
	ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]domain.Settlement, error)
}

type settlementUsecase struct {
	settlementRepo domain.Repository
	paymentRepo    paymentDomain.Repository
	outbox         outbox.Repository
	txManager      pgstore.TxManager
	evidence       evidenceclient.Client
}

func NewSettlementUsecase(settlementRepo domain.Repository, paymentRepo paymentDomain.Repository, outboxRepo outbox.Repository, txManager pgstore.TxManager, evidence evidenceclient.Client) SettlementUsecase {
	return &settlementUsecase{
		settlementRepo: settlementRepo,
		paymentRepo:    paymentRepo,
		outbox:         outboxRepo,
		txManager:      txManager,
		evidence:       evidence,
	}
}

func (uc *settlementUsecase) RecordSettlement(ctx context.Context, tenantID string, in RecordInput) (*domain.Settlement, error) {
	pi, err := uc.paymentRepo.GetByID(ctx, tenantID, in.PaymentIntentID)
	if err != nil {
		return nil, err
	}
	if pi == nil {
		return nil, paymentDomain.ErrNotFound
	}
	if pi.Status != paymentDomain.StatusCaptured {
		return nil, paymentDomain.ErrIllegalTransition
	}
	currency := in.CurrencyCode
	if currency == "" {
		currency = pi.CurrencyCode
	}

	// Cross-currency settlement must carry an FX rate snapshot (ZN-ADR-011 §6).
	var fx *paymentDomain.FXSnapshot
	if currency != pi.CurrencyCode {
		if in.FXRateID == "" || in.FXRateValue == "" {
			return nil, domain.ErrFXRateRequired
		}
		fx = &paymentDomain.FXSnapshot{
			RateID:         in.FXRateID,
			RateSource:     in.FXRateSource,
			RateValue:      in.FXRateValue,
			BaseCurrency:   pi.CurrencyCode,
			TargetCurrency: currency,
		}
		if in.FXRateTimestamp != nil {
			fx.RateTimestamp = *in.FXRateTimestamp
		}
	}

	var settledAt time.Time
	if in.SettledAt != nil {
		settledAt = *in.SettledAt
	}
	s, err := domain.New(domain.NewSettlementParams{
		ID:                  generateUUID(),
		PaymentIntentID:     pi.ID,
		TenantID:            tenantID,
		DataResidencyRegion: pi.DataResidencyRegion,
		ProviderName:        in.ProviderName,
		SettlementBatchID:   in.SettlementBatchID,
		SettlementFileRef:   in.SettlementFileRef,
		GrossAmountMinor:    in.GrossAmountMinor,
		FeeAmountMinor:      in.FeeAmountMinor,
		CurrencyCode:        currency,
		SettledAt:           settledAt,
		CorrelationID:       in.CorrelationID,
	})
	if err != nil {
		return nil, err
	}
	evidenceID, err := evidenceclient.Record(ctx, uc.evidence, &evidenceclient.AppendRequest{
		TenantID:            s.TenantID,
		AggregateType:       "Settlement",
		AggregateID:         s.ID,
		ProducerService:     "payments",
		OccurredAt:          time.Now().UTC(),
		DataResidencyRegion: s.DataResidencyRegion,
		Payload:             s,
	})
	if err != nil {
		return nil, fmt.Errorf("payments: settlement append evidence failed: %w", err)
	}
	s.EvidenceID = evidenceID

	from := pi.Status
	if err := pi.Settle(s.NetAmountMinor, currency, fx, s.SettledAt); err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.settlementRepo.Create(txCtx, s); err != nil {
			return err
		}
		if err := uc.paymentRepo.Update(txCtx, pi); err != nil {
			return err
		}
		ev := paymentDomain.NewTransitionEvent(pi, paymentDomain.EventSettlement, from, s.NetAmountMinor)
		ev.EvidenceID = s.EvidenceID
		if err := uc.paymentRepo.AppendEvent(txCtx, ev); err != nil {
			return err
		}
		return uc.emit(txCtx, s, pi)
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (uc *settlementUsecase) GetSettlement(ctx context.Context, tenantID, settlementID string) (*domain.Settlement, error) {
	s, err := uc.settlementRepo.GetByID(ctx, tenantID, settlementID)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, domain.ErrNotFound
	}
	return s, nil
}

func (uc *settlementUsecase) ListByIntent(ctx context.Context, tenantID, paymentIntentID string) ([]domain.Settlement, error) {
	return uc.settlementRepo.ListByIntent(ctx, tenantID, paymentIntentID)
}

// recordedEvent is the settlement plus what it paid, so billing can mark the
// invoice without asking payments. The invoice amount is what the customer paid
// in the invoice's currency, before the provider's fee and any FX.
type recordedEvent struct {
	*domain.Settlement
	InvoiceID               string `json:"invoice_id,omitempty"`
	InvoiceAmountMinorUnits int64  `json:"invoice_amount_minor_units"`
	InvoiceCurrencyCode     string `json:"invoice_currency_code"`
	Simulated               bool   `json:"simulated"`
}

func (uc *settlementUsecase) emit(ctx context.Context, s *domain.Settlement, pi *paymentDomain.PaymentIntent) error {
	envelopeJSON, err := pgstore.WrapEvent(paymentDomain.EventSettlementRecorded, s.TenantID, s.CorrelationID, recordedEvent{
		Settlement: s, InvoiceID: pi.InvoiceID, InvoiceAmountMinorUnits: pi.AmountMinorUnits, InvoiceCurrencyCode: pi.CurrencyCode, Simulated: pi.Simulated})
	if err != nil {
		return err
	}
	return uc.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "settlement",
		AggregateID:   s.ID,
		EventType:     paymentDomain.EventSettlementRecorded,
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
