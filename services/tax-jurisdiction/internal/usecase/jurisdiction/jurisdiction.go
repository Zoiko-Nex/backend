package jurisdiction

import (
	"context"
	"crypto/rand"
	"fmt"

	domain "zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	"zoikonex/tax-jurisdiction/internal/domain/outbox"
	pgstore "zoikonex/tax-jurisdiction/internal/repository/postgres"
)

type JurisdictionUsecase interface {
	CreatePolicy(ctx context.Context, tenantID, brandID, jurisdictionCode, countryCode, providerName, policyVersion, currencyCode string, categoryMap domain.CategoryMap) (*domain.JurisdictionPolicy, error)
	UpdatePolicy(ctx context.Context, tenantID, policyID, providerName, policyVersion, currencyCode string, categoryMap domain.CategoryMap) (*domain.JurisdictionPolicy, error)
	ActivatePolicy(ctx context.Context, tenantID, policyID string) (*domain.JurisdictionPolicy, error)
	SupersedePolicy(ctx context.Context, tenantID, policyID string) error
	GetPolicy(ctx context.Context, tenantID, policyID string) (*domain.JurisdictionPolicy, error)
	GetActivePolicy(ctx context.Context, tenantID, jurisdictionCode string) (*domain.JurisdictionPolicy, error)
	ListPolicies(ctx context.Context, tenantID, jurisdictionCode, status string, limit int, cursor string) ([]domain.JurisdictionPolicy, string, error)
}

type jurisdictionUsecase struct {
	repo       domain.JurisdictionPolicyRepository
	outboxRepo outbox.Repository
	txManager  pgstore.TxManager
}

func NewJurisdictionUsecase(repo domain.JurisdictionPolicyRepository, outboxRepo outbox.Repository, txManager pgstore.TxManager) JurisdictionUsecase {
	return &jurisdictionUsecase{repo: repo, outboxRepo: outboxRepo, txManager: txManager}
}

func (uc *jurisdictionUsecase) CreatePolicy(ctx context.Context, tenantID, brandID, jurisdictionCode, countryCode, providerName, policyVersion, currencyCode string, categoryMap domain.CategoryMap) (*domain.JurisdictionPolicy, error) {
	policy := &domain.JurisdictionPolicy{}
	if err := policy.Create(generateUUID(), tenantID, brandID, jurisdictionCode, countryCode, providerName, policyVersion, currencyCode, categoryMap); err != nil {
		return nil, err
	}
	if err := uc.repo.Create(ctx, policy); err != nil {
		return nil, err
	}
	return policy, nil
}

func (uc *jurisdictionUsecase) UpdatePolicy(ctx context.Context, tenantID, policyID, providerName, policyVersion, currencyCode string, categoryMap domain.CategoryMap) (*domain.JurisdictionPolicy, error) {
	var updated *domain.JurisdictionPolicy
	err := uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		policy, err := uc.repo.GetByID(txCtx, tenantID, policyID)
		if err != nil {
			return err
		}
		if policy == nil {
			return domain.ErrPolicyNotFound
		}
		if err := policy.UpdateDraft(providerName, policyVersion, currencyCode, categoryMap); err != nil {
			return err
		}
		if err := uc.repo.Update(txCtx, policy); err != nil {
			return err
		}
		updated = policy
		return nil
	})
	return updated, err
}

// ActivatePolicy moves a DRAFT policy to ACTIVE and supersedes any prior ACTIVE
// policy for the same jurisdiction (single source of truth per jurisdiction).
func (uc *jurisdictionUsecase) ActivatePolicy(ctx context.Context, tenantID, policyID string) (*domain.JurisdictionPolicy, error) {
	var activated *domain.JurisdictionPolicy
	err := uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		policy, err := uc.repo.GetByID(txCtx, tenantID, policyID)
		if err != nil {
			return err
		}
		if policy == nil {
			return domain.ErrPolicyNotFound
		}

		// Supersede the currently active policy for this jurisdiction, if any.
		current, err := uc.repo.GetActiveByJurisdiction(txCtx, tenantID, policy.JurisdictionCode)
		if err != nil {
			return err
		}
		if current != nil && current.ID != policy.ID {
			if err := current.Supersede(); err != nil {
				return err
			}
			if err := uc.repo.Update(txCtx, current); err != nil {
				return err
			}
		}

		if err := policy.Activate(); err != nil {
			return err
		}
		if err := uc.repo.Update(txCtx, policy); err != nil {
			return err
		}

		event := map[string]any{
			"policy_id":         policy.ID,
			"jurisdiction_code": policy.JurisdictionCode,
			"policy_version":    policy.PolicyVersion,
			"provider_name":     policy.ProviderName,
			"event_type":        "JurisdictionPolicyActivated",
		}
		envelopeJSON, err := pgstore.WrapEvent("tax.jurisdiction_policy.activated.v1", tenantID, "", event)
		if err != nil {
			return err
		}
		ob := &outbox.Outbox{AggregateType: "jurisdiction_policy", AggregateID: policy.ID, EventType: "tax.jurisdiction_policy.activated.v1", PayloadJSON: envelopeJSON}
		if err := uc.outboxRepo.Create(txCtx, ob); err != nil {
			return err
		}
		activated = policy
		return nil
	})
	return activated, err
}

func (uc *jurisdictionUsecase) SupersedePolicy(ctx context.Context, tenantID, policyID string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		policy, err := uc.repo.GetByID(txCtx, tenantID, policyID)
		if err != nil {
			return err
		}
		if policy == nil {
			return domain.ErrPolicyNotFound
		}
		if err := policy.Supersede(); err != nil {
			return err
		}
		return uc.repo.Update(txCtx, policy)
	})
}

func (uc *jurisdictionUsecase) GetPolicy(ctx context.Context, tenantID, policyID string) (*domain.JurisdictionPolicy, error) {
	policy, err := uc.repo.GetByID(ctx, tenantID, policyID)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, domain.ErrPolicyNotFound
	}
	return policy, nil
}

func (uc *jurisdictionUsecase) GetActivePolicy(ctx context.Context, tenantID, jurisdictionCode string) (*domain.JurisdictionPolicy, error) {
	policy, err := uc.repo.GetActiveByJurisdiction(ctx, tenantID, jurisdictionCode)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, domain.ErrPolicyNotFound
	}
	return policy, nil
}

func (uc *jurisdictionUsecase) ListPolicies(ctx context.Context, tenantID, jurisdictionCode, status string, limit int, cursor string) ([]domain.JurisdictionPolicy, string, error) {
	return uc.repo.ListByTenant(ctx, tenantID, jurisdictionCode, status, limit, cursor)
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
