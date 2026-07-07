package fraudrule

import (
	"context"
	"errors"
	"testing"

	domainfraudrule "zoikonex/fraud-risk/internal/domain/fraudrule"
)

func TestFraudRuleUsecase_CreateRule(t *testing.T) {
	t.Run("creates rule and writes outbox event", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		created, err := uc.CreateRule(context.Background(), "tn_1", "brand_1", "Velocity Check", "desc", domainfraudrule.RuleTypeVelocity, `{"max":10}`, "VELOCITY_ALERT", 50, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.Status != domainfraudrule.RuleStatusDraft {
			t.Errorf("expected status %s, got %s", domainfraudrule.RuleStatusDraft, created.Status)
		}
		if len(repo.rules) != 1 {
			t.Fatalf("expected 1 rule persisted, got %d", len(repo.rules))
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "RuleCreated" {
			t.Errorf("expected RuleCreated outbox event")
		}
	})

	t.Run("invalid rule type is rejected before persistence", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.CreateRule(context.Background(), "tn_1", "brand_1", "name", "desc", "NOT_A_TYPE", `{}`, "OUT", 50, "user_1")
		if !errors.Is(err, domainfraudrule.ErrInvalidRuleType) {
			t.Fatalf("expected ErrInvalidRuleType, got %v", err)
		}
		if len(repo.rules) != 0 {
			t.Errorf("expected no rule persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		_, err := uc.CreateRule(context.Background(), "tn_1", "brand_1", "name", "desc", domainfraudrule.RuleTypeVelocity, `{}`, "OUT", 50, "user_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestFraudRuleUsecase_GetRule(t *testing.T) {
	t.Run("returns persisted rule", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1"}
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.GetRule(context.Background(), "tn_1", "rule_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.ID != "rule_1" {
			t.Errorf("expected rule_1, got %s", got.ID)
		}
	})

	t.Run("returns ErrRuleNotFound when rule does not exist", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetRule(context.Background(), "tn_1", "does_not_exist")
		if !errors.Is(err, domainfraudrule.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})
}

func TestFraudRuleUsecase_ActivateRule(t *testing.T) {
	t.Run("activates a draft rule", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusDraft}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ActivateRule(context.Background(), "tn_1", "rule_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "rule_1")
		if stored.Status != domainfraudrule.RuleStatusActive {
			t.Errorf("expected status %s, got %s", domainfraudrule.RuleStatusActive, stored.Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "RuleActivated" {
			t.Errorf("expected RuleActivated outbox event")
		}
	})

	t.Run("errors when rule does not exist", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ActivateRule(context.Background(), "tn_1", "does_not_exist", "user_1")
		if !errors.Is(err, domainfraudrule.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})

	t.Run("illegal transition from an archived rule is rejected", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusArchived}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ActivateRule(context.Background(), "tn_1", "rule_1", "user_1")
		if !errors.Is(err, domainfraudrule.ErrInvalidRuleState) {
			t.Fatalf("expected ErrInvalidRuleState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestFraudRuleUsecase_DisableRule(t *testing.T) {
	t.Run("disables an active rule", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusActive}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.DisableRule(context.Background(), "tn_1", "rule_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "rule_1")
		if stored.Status != domainfraudrule.RuleStatusDisabled {
			t.Errorf("expected status %s, got %s", domainfraudrule.RuleStatusDisabled, stored.Status)
		}
	})

	t.Run("illegal transition from a draft rule is rejected", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusDraft}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.DisableRule(context.Background(), "tn_1", "rule_1", "user_1")
		if !errors.Is(err, domainfraudrule.ErrInvalidRuleState) {
			t.Fatalf("expected ErrInvalidRuleState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestFraudRuleUsecase_ArchiveRule(t *testing.T) {
	t.Run("archives a draft rule", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusDraft}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ArchiveRule(context.Background(), "tn_1", "rule_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "rule_1")
		if stored.Status != domainfraudrule.RuleStatusArchived {
			t.Errorf("expected status %s, got %s", domainfraudrule.RuleStatusArchived, stored.Status)
		}
	})

	t.Run("illegal transition from an active rule is rejected", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusActive}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewFraudRuleUsecase(repo, outboxRepo, &fakeTxManager{})

		err := uc.ArchiveRule(context.Background(), "tn_1", "rule_1", "user_1")
		if !errors.Is(err, domainfraudrule.ErrInvalidRuleState) {
			t.Fatalf("expected ErrInvalidRuleState, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition")
		}
	})
}

func TestFraudRuleUsecase_UpdateRuleConfig(t *testing.T) {
	t.Run("updates config of a draft rule", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusDraft, RuleType: domainfraudrule.RuleTypeVelocity}
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdateRuleConfig(context.Background(), "tn_1", "rule_1", "new name", "new desc", `{"a":1}`, "OUT", 70, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := repo.GetByID(context.Background(), "tn_1", "rule_1")
		if stored.Name != "new name" {
			t.Errorf("expected name to be updated, got %s", stored.Name)
		}
		if stored.OutputScore != 70 {
			t.Errorf("expected output score 70, got %d", stored.OutputScore)
		}
	})

	t.Run("rejects update on an active (non-editable) rule", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusActive, RuleType: domainfraudrule.RuleTypeVelocity}
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdateRuleConfig(context.Background(), "tn_1", "rule_1", "new name", "new desc", `{"a":1}`, "OUT", 70, "user_1")
		if !errors.Is(err, domainfraudrule.ErrRuleNotEditable) {
			t.Fatalf("expected ErrRuleNotEditable, got %v", err)
		}
		if repo.updateCalls != 0 {
			t.Errorf("expected no update call on non-editable rule")
		}
	})

	t.Run("errors when rule does not exist", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdateRuleConfig(context.Background(), "tn_1", "does_not_exist", "n", "d", "{}", "OUT", 1, "user_1")
		if !errors.Is(err, domainfraudrule.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})
}

func TestFraudRuleUsecase_ListActiveRules(t *testing.T) {
	t.Run("lists only active rules for a tenant", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1", Status: domainfraudrule.RuleStatusActive}
		repo.rules["rule_2"] = &domainfraudrule.FraudRule{ID: "rule_2", TenantID: "tn_1", Status: domainfraudrule.RuleStatusDraft}
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, err := uc.ListActiveRules(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 active rule, got %d", len(got))
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.ListActiveRules(context.Background(), "")
		if err == nil {
			t.Fatalf("expected error for missing tenant ID")
		}
	})
}

func TestFraudRuleUsecase_ListRules(t *testing.T) {
	t.Run("lists rules for a tenant", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		repo.rules["rule_1"] = &domainfraudrule.FraudRule{ID: "rule_1", TenantID: "tn_1"}
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		got, _, err := uc.ListRules(context.Background(), "tn_1", 10, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 rule, got %d", len(got))
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		repo := newFakeFraudRuleRepo()
		uc := NewFraudRuleUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, _, err := uc.ListRules(context.Background(), "", 10, "")
		if err == nil {
			t.Fatalf("expected error for missing tenant ID")
		}
	})
}
