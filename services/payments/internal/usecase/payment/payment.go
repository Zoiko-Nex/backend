// Package payment is the Payments usecase layer. It owns the mutating
// transaction boundaries: every state change persists the aggregate, appends an
// immutable payment_events row, and writes the integration event to the
// transactional outbox — all inside one DB transaction (ai-build-contract §5).
//
// Provider traffic crosses the provider.Gateway port only (ai-build-contract
// §7). The usecase never imports an HTTP/SDK client directly.
package payment

import (
	"context"
	"errors"
	"crypto/rand"
	"fmt"
	"time"

	"zoikonex/payments/internal/domain/outbox"
	domain "zoikonex/payments/internal/domain/payment"
	"zoikonex/payments/internal/domain/provider"
	pgstore "zoikonex/payments/internal/repository/postgres"

	"github.com/zoiko/zoikonex/packages/platform/evidenceclient"
)

// CreateInput is everything Billing supplies to open a payment intent.
type CreateInput struct {
	InvoiceID          string
	AccountID          string
	CustomerID         string
	PaymentRail        string
	ProviderName       string
	AmountMinorUnits   int64
	CurrencyCode       string
	PaymentMethodToken string
	JurisdictionCode   string
	IdempotencyKey     string
	CorrelationID      string
	CausationID        string
	TraceID            string
}

type Dashboard struct {
	IntentsByStatus map[string]int `json:"intents_by_status"` // real payments only
	SimulatedIntents int           `json:"simulated_intents"`
}

type PaymentUsecase interface {
	CreateIntent(ctx context.Context, tenantID, brandID string, in CreateInput) (*domain.PaymentIntent, error)
	Authorise(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error)
	Capture(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error)
	Void(ctx context.Context, tenantID, intentID, reason string) (*domain.PaymentIntent, error)
	GetIntent(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error)
	ListByAccount(ctx context.Context, tenantID, accountID, status string, limit int, cursor string) ([]domain.PaymentIntent, string, error)
	ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]domain.PaymentIntent, string, error)
	ListEvents(ctx context.Context, tenantID, intentID string) ([]domain.PaymentEvent, error)
	GetDashboard(ctx context.Context, tenantID string) (*Dashboard, error)
}

type paymentUsecase struct {
	repo      domain.Repository
	outbox    outbox.Repository
	gateway   provider.Gateway
	txManager pgstore.TxManager
	evidence  evidenceclient.Client
}

func NewPaymentUsecase(repo domain.Repository, outboxRepo outbox.Repository, gateway provider.Gateway, txManager pgstore.TxManager, evidence evidenceclient.Client) PaymentUsecase {
	return &paymentUsecase{repo: repo, outbox: outboxRepo, gateway: gateway, txManager: txManager, evidence: evidence}
}

// CreateIntent opens a payment intent in CREATED. Idempotent on
// (tenant_id, idempotency_key): a duplicate returns the existing intent.
func (uc *paymentUsecase) CreateIntent(ctx context.Context, tenantID, brandID string, in CreateInput) (*domain.PaymentIntent, error) {
	if in.IdempotencyKey == "" {
		return nil, domain.ErrMissingIdempotacy
	}

	existing, err := uc.repo.FindByIdempotencyKey(ctx, tenantID, in.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	pi, err := domain.NewIntent(domain.NewIntentParams{
		ID:                 generateUUID(),
		TenantID:           tenantID,
		BrandID:            brandID,
		JurisdictionCode:   in.JurisdictionCode,
		InvoiceID:          in.InvoiceID,
		AccountID:          in.AccountID,
		CustomerID:         in.CustomerID,
		PaymentRail:        in.PaymentRail,
		ProviderName:       in.ProviderName,
		AmountMinorUnits:   in.AmountMinorUnits,
		CurrencyCode:       in.CurrencyCode,
		PaymentMethodToken: in.PaymentMethodToken,
		IdempotencyKey:     in.IdempotencyKey,
		CorrelationID:      in.CorrelationID,
		CausationID:        in.CausationID,
		TraceID:            in.TraceID,
	})
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.repo.Create(txCtx, pi); err != nil {
			return err
		}
		ev := domain.NewTransitionEvent(pi, domain.EventCreated, "", pi.AmountMinorUnits)
		if err := uc.repo.AppendEvent(txCtx, ev); err != nil {
			return err
		}
		return uc.emit(txCtx, domain.EventIntentCreated, pi)
	})
	if err != nil {
		return nil, err
	}
	return pi, nil
}

// Authorise requests authorization from the provider (via the adapter boundary)
// and transitions CREATED → AUTHORISED. Re-authorising an already-authorised
// intent is idempotent. Declines transition the intent to FAILED.
func (uc *paymentUsecase) Authorise(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error) {
	pi, err := uc.load(ctx, tenantID, intentID)
	if err != nil {
		return nil, err
	}
	if pi.Status == domain.StatusAuthorised {
		return pi, nil // idempotent replay
	}
	if pi.Status != domain.StatusCreated {
		return nil, domain.ErrIllegalTransition
	}

	res, err := uc.gateway.Authorize(ctx, provider.AuthorizeRequest{
		PaymentIntentID:    pi.ID,
		PaymentRail:        pi.PaymentRail,
		ProviderName:       pi.ProviderName,
		PaymentMethodToken: pi.PaymentMethodToken,
		AmountMinorUnits:   pi.AmountMinorUnits,
		CurrencyCode:       pi.CurrencyCode,
		IdempotencyKey:     pi.IdempotencyKey,
		CorrelationID:      pi.CorrelationID,
	})
	if err != nil {
		return nil, gatewayError(err)
	}

	// Record whether a real provider produced this result, so a simulated
	// approval is never stored or published as a real one.
	pi.Simulated = res.Simulated
	now := time.Now().UTC()
	switch {
	case res.Pending:
		// Async rail: provider will confirm via webhook. Record the reference,
		// stay CREATED.
		from := pi.Status
		if err := pi.MarkAuthorisationPending(res.ProviderPaymentID); err != nil {
			return nil, err
		}
		if err := uc.persist(ctx, pi, domain.EventWebhook, from, 0, ""); err != nil {
			return nil, err
		}
		return pi, nil

	case !res.Approved:
		from := pi.Status
		if err := pi.Fail(declineText(res), now); err != nil {
			return nil, err
		}
		if err := uc.persistWithEmit(ctx, pi, domain.EventFailure, from, 0, "", domain.EventPaymentFailed); err != nil {
			return nil, err
		}
		return pi, nil

	default:
		from := pi.Status
		if err := pi.Authorise(res.ProviderPaymentID, now); err != nil {
			return nil, err
		}
		if err := uc.persistWithEmit(ctx, pi, domain.EventAuthorisation, from, pi.AmountMinorUnits, "", domain.EventAuthorised); err != nil {
			return nil, err
		}
		return pi, nil
	}
}

// Capture transitions AUTHORISED → CAPTURED (crossing the Class A boundary) and
// stamps an evidence reference. Idempotent if already captured.
func (uc *paymentUsecase) Capture(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error) {
	pi, err := uc.load(ctx, tenantID, intentID)
	if err != nil {
		return nil, err
	}
	if pi.Status == domain.StatusCaptured {
		return pi, nil // idempotent replay
	}
	if pi.Status != domain.StatusAuthorised {
		return nil, domain.ErrIllegalTransition
	}

	res, err := uc.gateway.Capture(ctx, provider.CaptureRequest{
		PaymentIntentID:   pi.ID,
		ProviderName:      pi.ProviderName,
		ProviderPaymentID: pi.ProviderPaymentID,
		AmountMinorUnits:  pi.AmountMinorUnits,
		CurrencyCode:      pi.CurrencyCode,
		IdempotencyKey:    pi.IdempotencyKey,
		CorrelationID:     pi.CorrelationID,
	})
	if err != nil {
		return nil, gatewayError(err)
	}
	if !res.Captured && !res.Pending {
		return nil, fmt.Errorf("%w: provider did not capture: %s", provider.ErrProviderUnavailable, res.FailureReason)
	}

	pi.Simulated = pi.Simulated || res.Simulated
	from := pi.Status
	if err := pi.Capture(res.ProviderPaymentID, time.Now().UTC()); err != nil {
		return nil, err
	}
	// Evidence requirement: no charge is complete without an evidence_id (ZN-ADR-012).
	evidenceID, err := evidenceclient.Record(ctx, uc.evidence, &evidenceclient.AppendRequest{
		TenantID:            pi.TenantID,
		BrandID:             pi.BrandID,
		AggregateType:       "PaymentIntent",
		AggregateID:         pi.ID,
		ProducerService:     "payments",
		OccurredAt:          time.Now().UTC(),
		JurisdictionCode:    pi.JurisdictionCode,
		DataResidencyRegion: pi.DataResidencyRegion,
		Payload:             pi,
	})
	if err != nil {
		return nil, fmt.Errorf("payments: append evidence failed: %w", err)
	}
	pi.EvidenceID = evidenceID

	if err := uc.persistWithEmit(ctx, pi, domain.EventCapture, from, pi.AmountMinorUnits, pi.EvidenceID, domain.EventCaptureSucceeded); err != nil {
		return nil, err
	}
	return pi, nil
}

// Void cancels a CREATED/AUTHORISED intent before funds are captured.
func (uc *paymentUsecase) Void(ctx context.Context, tenantID, intentID, reason string) (*domain.PaymentIntent, error) {
	pi, err := uc.load(ctx, tenantID, intentID)
	if err != nil {
		return nil, err
	}
	if pi.Status == domain.StatusVoided {
		return pi, nil // idempotent replay
	}
	from := pi.Status
	if err := pi.Void(reason, time.Now().UTC()); err != nil {
		return nil, err
	}
	if err := uc.persistWithEmit(ctx, pi, domain.EventVoid, from, 0, "", domain.EventPaymentVoided); err != nil {
		return nil, err
	}
	return pi, nil
}

func (uc *paymentUsecase) GetIntent(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error) {
	return uc.load(ctx, tenantID, intentID)
}

func (uc *paymentUsecase) ListByAccount(ctx context.Context, tenantID, accountID, status string, limit int, cursor string) ([]domain.PaymentIntent, string, error) {
	return uc.repo.ListByAccount(ctx, tenantID, accountID, status, limit, cursor)
}

func (uc *paymentUsecase) ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]domain.PaymentIntent, string, error) {
	return uc.repo.ListByTenant(ctx, tenantID, status, limit, cursor)
}

func (uc *paymentUsecase) ListEvents(ctx context.Context, tenantID, intentID string) ([]domain.PaymentEvent, error) {
	if _, err := uc.load(ctx, tenantID, intentID); err != nil {
		return nil, err
	}
	return uc.repo.ListEvents(ctx, tenantID, intentID)
}

func (uc *paymentUsecase) GetDashboard(ctx context.Context, tenantID string) (*Dashboard, error) {
	byStatus, err := uc.repo.CountByStatus(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	simulated, err := uc.repo.CountSimulated(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return &Dashboard{IntentsByStatus: byStatus, SimulatedIntents: simulated}, nil
}

// ─── internal helpers ─────────────────────────────────────────────────────────

func (uc *paymentUsecase) load(ctx context.Context, tenantID, intentID string) (*domain.PaymentIntent, error) {
	pi, err := uc.repo.GetByID(ctx, tenantID, intentID)
	if err != nil {
		return nil, err
	}
	if pi == nil {
		return nil, domain.ErrNotFound
	}
	return pi, nil
}

// persist updates the intent and appends the audit event, no integration event.
func (uc *paymentUsecase) persist(ctx context.Context, pi *domain.PaymentIntent, eventType, fromStatus string, amountMinor int64, evidenceID string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.repo.Update(txCtx, pi); err != nil {
			return err
		}
		ev := domain.NewTransitionEvent(pi, eventType, fromStatus, amountMinor)
		ev.EvidenceID = evidenceID
		return uc.repo.AppendEvent(txCtx, ev)
	})
}

// persistWithEmit updates the intent, appends the audit event, and writes the
// integration event to the outbox — all in one transaction.
func (uc *paymentUsecase) persistWithEmit(ctx context.Context, pi *domain.PaymentIntent, eventType, fromStatus string, amountMinor int64, evidenceID, integrationEvent string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.repo.Update(txCtx, pi); err != nil {
			return err
		}
		ev := domain.NewTransitionEvent(pi, eventType, fromStatus, amountMinor)
		ev.EvidenceID = evidenceID
		if err := uc.repo.AppendEvent(txCtx, ev); err != nil {
			return err
		}
		return uc.emit(txCtx, integrationEvent, pi)
	})
}

func (uc *paymentUsecase) emit(ctx context.Context, eventName string, pi *domain.PaymentIntent) error {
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

func declineText(res provider.AuthorizeResult) string {
	if res.DeclineReason != "" {
		return res.DeclineReason
	}
	if res.DeclineCode != "" {
		return res.DeclineCode
	}
	return "authorization declined by provider"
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
