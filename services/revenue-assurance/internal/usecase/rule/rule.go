package rule

import (
	"context"
	"crypto/rand"
	"fmt"

	domain "zoikonex/revenue-assurance/internal/domain/rule"
	recon "zoikonex/revenue-assurance/internal/domain/reconciliation"
	pgstore "zoikonex/revenue-assurance/internal/repository/postgres"
)

// AssuranceRuleUsecase defines the application-level operations for assurance rules.
type AssuranceRuleUsecase interface {
	CreateRule(ctx context.Context, tenantID, brandID, name, description, ruleType, configJSON, applicableRunType, createdBy string) (*domain.AssuranceRule, error)
	GetRule(ctx context.Context, tenantID, ruleID string) (*domain.AssuranceRule, error)
	ListRules(ctx context.Context, tenantID string, limit int, cursor string) ([]domain.AssuranceRule, string, error)
	ListActiveRules(ctx context.Context, tenantID string) ([]domain.AssuranceRule, error)
	ListRulesByRunType(ctx context.Context, tenantID, runType string) ([]domain.AssuranceRule, error)
	ActivateRule(ctx context.Context, tenantID, ruleID, updatedBy string) error
	DisableRule(ctx context.Context, tenantID, ruleID, updatedBy string) error
	ArchiveRule(ctx context.Context, tenantID, ruleID, updatedBy string) error
	UpdateRuleConfig(ctx context.Context, tenantID, ruleID, name, description, configJSON, applicableRunType, updatedBy string) error
}

type assuranceRuleUsecase struct {
	ruleRepo   domain.AssuranceRuleRepository
	outboxRepo recon.OutboxRepository
	txManager  pgstore.TxManager
}

func NewAssuranceRuleUsecase(
	ruleRepo domain.AssuranceRuleRepository,
	outboxRepo recon.OutboxRepository,
	txManager pgstore.TxManager,
) AssuranceRuleUsecase {
	return &assuranceRuleUsecase{
		ruleRepo:   ruleRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (uc *assuranceRuleUsecase) CreateRule(ctx context.Context, tenantID, brandID, name, description, ruleType, configJSON, applicableRunType, createdBy string) (*domain.AssuranceRule, error) {
	r := &domain.AssuranceRule{}
	id := generateUUID()

	event, err := r.Create(id, tenantID, brandID, name, description, ruleType, configJSON, applicableRunType, createdBy)
	if err != nil {
		return nil, err
	}

	err = uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := uc.ruleRepo.Create(txCtx, r); err != nil {
			return err
		}

		eventName := "assurance.rule.created.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "assurance_rule",
			AggregateID:   r.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})

	if err != nil {
		return nil, err
	}
	return r, nil
}

func (uc *assuranceRuleUsecase) GetRule(ctx context.Context, tenantID, ruleID string) (*domain.AssuranceRule, error) {
	r, err := uc.ruleRepo.GetByID(ctx, tenantID, ruleID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, domain.ErrRuleNotFound
	}
	return r, nil
}

func (uc *assuranceRuleUsecase) ListRules(ctx context.Context, tenantID string, limit int, cursor string) ([]domain.AssuranceRule, string, error) {
	return uc.ruleRepo.ListByTenant(ctx, tenantID, limit, cursor)
}

func (uc *assuranceRuleUsecase) ListActiveRules(ctx context.Context, tenantID string) ([]domain.AssuranceRule, error) {
	return uc.ruleRepo.ListActive(ctx, tenantID)
}

func (uc *assuranceRuleUsecase) ListRulesByRunType(ctx context.Context, tenantID, runType string) ([]domain.AssuranceRule, error) {
	return uc.ruleRepo.ListByRunType(ctx, tenantID, runType)
}

func (uc *assuranceRuleUsecase) ActivateRule(ctx context.Context, tenantID, ruleID, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		r, err := uc.ruleRepo.GetByID(txCtx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if r == nil {
			return domain.ErrRuleNotFound
		}

		event, err := r.Activate(updatedBy)
		if err != nil {
			return err
		}

		if err := uc.ruleRepo.Update(txCtx, r); err != nil {
			return err
		}

		eventName := "assurance.rule.activated.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "assurance_rule",
			AggregateID:   r.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *assuranceRuleUsecase) DisableRule(ctx context.Context, tenantID, ruleID, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		r, err := uc.ruleRepo.GetByID(txCtx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if r == nil {
			return domain.ErrRuleNotFound
		}

		event, err := r.Disable(updatedBy)
		if err != nil {
			return err
		}

		if err := uc.ruleRepo.Update(txCtx, r); err != nil {
			return err
		}

		eventName := "assurance.rule.disabled.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "assurance_rule",
			AggregateID:   r.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *assuranceRuleUsecase) ArchiveRule(ctx context.Context, tenantID, ruleID, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		r, err := uc.ruleRepo.GetByID(txCtx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if r == nil {
			return domain.ErrRuleNotFound
		}

		event, err := r.Archive(updatedBy)
		if err != nil {
			return err
		}

		if err := uc.ruleRepo.Update(txCtx, r); err != nil {
			return err
		}

		eventName := "assurance.rule.archived.v1"
		envelopeJSON, err := pgstore.WrapEvent(eventName, tenantID, "", event)
		if err != nil {
			return err
		}

		outbox := &recon.Outbox{
			AggregateType: "assurance_rule",
			AggregateID:   r.ID,
			EventType:     eventName,
			PayloadJSON:   envelopeJSON,
		}
		return uc.outboxRepo.Create(txCtx, outbox)
	})
}

func (uc *assuranceRuleUsecase) UpdateRuleConfig(ctx context.Context, tenantID, ruleID, name, description, configJSON, applicableRunType, updatedBy string) error {
	return uc.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		r, err := uc.ruleRepo.GetByID(txCtx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if r == nil {
			return domain.ErrRuleNotFound
		}

		if err := r.UpdateConfig(name, description, configJSON, applicableRunType, updatedBy); err != nil {
			return err
		}

		return uc.ruleRepo.Update(txCtx, r)
	})
}

func generateUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
