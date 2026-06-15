package fraudrule

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	"zoikonex/fraud-risk/internal/domain/fraudrule"
	"zoikonex/fraud-risk/internal/repository/postgres"
)

// FraudRuleUsecase defines the application-level operations for fraud rule management.
type FraudRuleUsecase interface {
	CreateRule(ctx context.Context, tenantID, brandID, name, description, ruleType, configJSON, outputType string, outputScore int, createdBy string) (*fraudrule.FraudRule, error)
	GetRule(ctx context.Context, tenantID, ruleID string) (*fraudrule.FraudRule, error)
	ActivateRule(ctx context.Context, tenantID, ruleID, updatedBy string) error
	DisableRule(ctx context.Context, tenantID, ruleID, updatedBy string) error
	ArchiveRule(ctx context.Context, tenantID, ruleID, updatedBy string) error
	UpdateRuleConfig(ctx context.Context, tenantID, ruleID, name, description, configJSON, outputType string, outputScore int, updatedBy string) error
	ListActiveRules(ctx context.Context, tenantID string) ([]fraudrule.FraudRule, error)
	ListRules(ctx context.Context, tenantID string, limit int, cursor string) ([]fraudrule.FraudRule, string, error)
}

type fraudRuleUsecase struct {
	repo       fraudrule.FraudRuleRepository
	outboxRepo fraudcase.OutboxRepository
	txManager  postgres.TxManager
}

func NewFraudRuleUsecase(
	repo fraudrule.FraudRuleRepository,
	outboxRepo fraudcase.OutboxRepository,
	txManager postgres.TxManager,
) FraudRuleUsecase {
	return &fraudRuleUsecase{
		repo:       repo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *fraudRuleUsecase) CreateRule(ctx context.Context, tenantID, brandID, name, description, ruleType, configJSON, outputType string, outputScore int, createdBy string) (*fraudrule.FraudRule, error) {
	var created *fraudrule.FraudRule

	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		rule := &fraudrule.FraudRule{}
		event, err := rule.Create("", tenantID, brandID, name, description, ruleType, configJSON, outputType, outputScore, createdBy)
		if err != nil {
			return err
		}

		if err := u.repo.Create(ctx, rule); err != nil {
			return err
		}

		if err := u.publishEvent(ctx, "FraudRule", rule.ID, event.EventType, event); err != nil {
			return err
		}

		created = rule
		return nil
	})

	return created, err
}

func (u *fraudRuleUsecase) GetRule(ctx context.Context, tenantID, ruleID string) (*fraudrule.FraudRule, error) {
	rule, err := u.repo.GetByID(ctx, tenantID, ruleID)
	if err != nil {
		return nil, err
	}
	if rule == nil {
		return nil, fraudrule.ErrRuleNotFound
	}
	return rule, nil
}

func (u *fraudRuleUsecase) ActivateRule(ctx context.Context, tenantID, ruleID, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		rule, err := u.repo.GetByID(ctx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if rule == nil {
			return fraudrule.ErrRuleNotFound
		}

		event, err := rule.Activate(updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, rule); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudRule", rule.ID, event.EventType, event)
	})
}

func (u *fraudRuleUsecase) DisableRule(ctx context.Context, tenantID, ruleID, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		rule, err := u.repo.GetByID(ctx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if rule == nil {
			return fraudrule.ErrRuleNotFound
		}

		event, err := rule.Disable(updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, rule); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudRule", rule.ID, event.EventType, event)
	})
}

func (u *fraudRuleUsecase) ArchiveRule(ctx context.Context, tenantID, ruleID, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		rule, err := u.repo.GetByID(ctx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if rule == nil {
			return fraudrule.ErrRuleNotFound
		}

		event, err := rule.Archive(updatedBy)
		if err != nil {
			return err
		}

		if err := u.repo.Update(ctx, rule); err != nil {
			return err
		}

		return u.publishEvent(ctx, "FraudRule", rule.ID, event.EventType, event)
	})
}

func (u *fraudRuleUsecase) UpdateRuleConfig(ctx context.Context, tenantID, ruleID, name, description, configJSON, outputType string, outputScore int, updatedBy string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		rule, err := u.repo.GetByID(ctx, tenantID, ruleID)
		if err != nil {
			return err
		}
		if rule == nil {
			return fraudrule.ErrRuleNotFound
		}

		if err := rule.UpdateConfig(name, description, configJSON, outputType, outputScore, updatedBy); err != nil {
			return err
		}

		return u.repo.Update(ctx, rule)
	})
}

func (u *fraudRuleUsecase) ListActiveRules(ctx context.Context, tenantID string) ([]fraudrule.FraudRule, error) {
	if tenantID == "" {
		return nil, errors.New("tenant ID is required")
	}
	return u.repo.ListActive(ctx, tenantID)
}

func (u *fraudRuleUsecase) ListRules(ctx context.Context, tenantID string, limit int, cursor string) ([]fraudrule.FraudRule, string, error) {
	if tenantID == "" {
		return nil, "", errors.New("tenant ID is required")
	}
	return u.repo.ListByTenant(ctx, tenantID, limit, cursor)
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func (u *fraudRuleUsecase) publishEvent(ctx context.Context, aggregateType, aggregateID, eventType string, event any) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}

	outboxMsg := &fraudcase.Outbox{
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     eventType,
		PayloadJSON:   string(payload),
		Status:        "PENDING",
	}

	return u.outboxRepo.Create(ctx, outboxMsg)
}
