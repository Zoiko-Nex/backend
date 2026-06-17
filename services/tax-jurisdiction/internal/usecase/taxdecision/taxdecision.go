package taxdecision

import (
	"context"
	"crypto/rand"
	"fmt"

	exemptionDomain "zoikonex/tax-jurisdiction/internal/domain/exemption"
	jurisdictionDomain "zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	"zoikonex/tax-jurisdiction/internal/domain/outbox"
	domain "zoikonex/tax-jurisdiction/internal/domain/taxdecision"
	pgstore "zoikonex/tax-jurisdiction/internal/repository/postgres"
)

// DetermineInput carries everything Billing supplies when it asks the engine to
// determine tax. The engine resolves the active jurisdiction policy, checks for
// an exemption, computes the tax, and records an immutable decision.
type DetermineInput struct {
	CustomerID              string
	AggregateType           string
	AggregateID             string
	JurisdictionCode        string
	TaxCategory             string
	UsageType               string
	TaxableAmountMinorUnits int64
	CurrencyCode            string
	CorrelationID           string
	CausationID             string
	TraceID                 string
}

type Dashboard struct {
	DecisionsByJurisdiction map[string]int `json:"decisions_by_jurisdiction"`
	FallbackDecisionCount   int            `json:"fallback_decision_count"`
}

type TaxDecisionUsecase interface {
	// DetermineTax is the synchronous engine call (P1-7). It is idempotent only
	// at the storage layer; callers should pass a stable aggregate to dedupe.
	DetermineTax(ctx context.Context, tenantID, brandID string, in DetermineInput) (*domain.TaxDecision, error)
	GetDecision(ctx context.Context, tenantID, decisionID string) (*domain.TaxDecision, error)
	ListByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]domain.TaxDecision, error)
	ListDecisions(ctx context.Context, tenantID, jurisdictionCode string, limit int, cursor string) ([]domain.TaxDecision, string, error)
	GetDashboard(ctx context.Context, tenantID string) (*Dashboard, error)
}

type taxDecisionUsecase struct {
	decisionRepo  domain.TaxDecisionRepository
	policyRepo    jurisdictionDomain.JurisdictionPolicyRepository
	exemptionRepo exemptionDomain.ExemptionRepository
	outboxRepo    outbox.Repository
	txManager     pgstore.TxManager
}

func NewTaxDecisionUsecase(
	decisionRepo domain.TaxDecisionRepository,
	policyRepo jurisdictionDomain.JurisdictionPolicyRepository,
	exemptionRepo exemptionDomain.ExemptionRepository,
	outboxRepo outbox.Repository,
	txManager pgstore.TxManager,
) TaxDecisionUsecase {
	return &taxDecisionUsecase{
		decisionRepo:  decisionRepo,
		policyRepo:    policyRepo,
		exemptionRepo: exemptionRepo,
		outboxRepo:    outboxRepo,
		txManager:     txManager,
	}
}

func (uc *taxDecisionUsecase) DetermineTax(ctx context.Context, tenantID, brandID string, in DetermineInput) (*domain.TaxDecision, error) {
	if in.JurisdictionCode == "" {
		return nil, jurisdictionDomain.ErrMissingJurisdiction
	}

	// 1. Resolve the active jurisdiction policy (the versioned tax law).
	policy, err := uc.policyRepo.GetActiveByJurisdiction(ctx, tenantID, in.JurisdictionCode)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, jurisdictionDomain.ErrPolicyNotFound
	}

	req := domain.Request{
		TenantID:                tenantID,
		BrandID:                 brandID,
		AggregateType:           in.AggregateType,
		AggregateID:             in.AggregateID,
		TaxCategory:             in.TaxCategory,
		UsageType:               in.UsageType,
		TaxableAmountMinorUnits: in.TaxableAmountMinorUnits,
		CurrencyCode:            in.CurrencyCode,
		CorrelationID:           in.CorrelationID,
		CausationID:             in.CausationID,
		TraceID:                 in.TraceID,
	}

	// 2. Check for a validated exemption certificate for this customer.
	var (
		decision *domain.TaxDecision
		event    *domain.DecisionEvent
	)
	id := generateUUID()

	if in.CustomerID != "" {
		exempt, err := uc.exemptionRepo.FindActiveFor(ctx, tenantID, in.CustomerID, in.JurisdictionCode, in.TaxCategory)
		if err != nil {
			return nil, err
		}
		if exempt != nil {
			decision, event, err = domain.ZeroRated(id, policy, req, exempt.ID, exempt.CertificateRef)
			if err != nil {
				return nil, err
			}
		}
	}

	// 3. No exemption → compute tax from the policy rate table.
	if decision == nil {
		decision, event, err = domain.Determine(id, policy, req)
		if err != nil {
			return nil, err
		}
	}

	// 4. Persist the immutable decision and emit the event in one transaction.
	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.decisionRepo.Create(txCtx, decision); err != nil {
			return err
		}
		envelopeJSON, err := pgstore.WrapEvent("tax.decision.recorded.v1", tenantID, in.CorrelationID, event)
		if err != nil {
			return err
		}
		ob := &outbox.Outbox{
			AggregateType: "tax_decision",
			AggregateID:   decision.ID,
			EventType:     "tax.decision.recorded.v1",
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, ob)
	})
	if err != nil {
		return nil, err
	}
	return decision, nil
}

func (uc *taxDecisionUsecase) GetDecision(ctx context.Context, tenantID, decisionID string) (*domain.TaxDecision, error) {
	d, err := uc.decisionRepo.GetByID(ctx, tenantID, decisionID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, domain.ErrDecisionNotFound
	}
	return d, nil
}

func (uc *taxDecisionUsecase) ListByAggregate(ctx context.Context, tenantID, aggregateType, aggregateID string) ([]domain.TaxDecision, error) {
	return uc.decisionRepo.ListByAggregate(ctx, tenantID, aggregateType, aggregateID)
}

func (uc *taxDecisionUsecase) ListDecisions(ctx context.Context, tenantID, jurisdictionCode string, limit int, cursor string) ([]domain.TaxDecision, string, error) {
	return uc.decisionRepo.ListByTenant(ctx, tenantID, jurisdictionCode, limit, cursor)
}

func (uc *taxDecisionUsecase) GetDashboard(ctx context.Context, tenantID string) (*Dashboard, error) {
	byJurisdiction, err := uc.decisionRepo.CountByJurisdiction(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	fallbacks, err := uc.decisionRepo.CountFallbacks(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return &Dashboard{
		DecisionsByJurisdiction: byJurisdiction,
		FallbackDecisionCount:   fallbacks,
	}, nil
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
