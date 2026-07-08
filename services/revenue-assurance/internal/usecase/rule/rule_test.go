package rule

import (
	"context"
	"errors"
	"testing"

	domain "zoikonex/revenue-assurance/internal/domain/rule"
)

func TestAssuranceRuleUsecase_CreateRule(t *testing.T) {
	t.Run("creates a rule and writes an outbox event", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		r, err := uc.CreateRule(context.Background(), "tn_1", "brand_1", "usage completeness", "desc",
			domain.RuleTypeCompleteness, `{"source_domain":"usage"}`, "USAGE_TO_RATING", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != domain.RuleStatusDraft {
			t.Errorf("expected status %s, got %s", domain.RuleStatusDraft, r.Status)
		}
		if r.ID == "" {
			t.Errorf("expected a generated rule ID")
		}
		if len(ruleRepo.rules) != 1 {
			t.Errorf("expected 1 rule persisted, got %d", len(ruleRepo.rules))
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "assurance.rule.created.v1" {
			t.Errorf("expected assurance.rule.created.v1 outbox event, got %+v", outboxRepo.messages)
		}
	})

	t.Run("invalid rule type is rejected before persistence", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		_, err := uc.CreateRule(context.Background(), "tn_1", "brand_1", "name", "desc",
			"NOT_A_TYPE", `{}`, "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, domain.ErrInvalidRuleType) {
			t.Fatalf("expected ErrInvalidRuleType, got %v", err)
		}
		if len(ruleRepo.rules) != 0 {
			t.Errorf("expected no rule persisted on validation failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on validation failure")
		}
	})

	t.Run("repository failure propagates and skips outbox write", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.createErr = errors.New("db unavailable")
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		_, err := uc.CreateRule(context.Background(), "tn_1", "brand_1", "name", "desc",
			domain.RuleTypeCompleteness, `{"a":1}`, "USAGE_TO_RATING", "user_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox message when persistence fails")
		}
	})
}

func TestAssuranceRuleUsecase_GetRule(t *testing.T) {
	t.Run("returns the rule when found", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusDraft}
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		r, err := uc.GetRule(context.Background(), "tn_1", "rule_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.ID != "rule_1" {
			t.Errorf("expected rule_1, got %s", r.ID)
		}
	})

	t.Run("returns ErrRuleNotFound when missing", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetRule(context.Background(), "tn_1", "does_not_exist")
		if !errors.Is(err, domain.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})

	t.Run("repository failure propagates", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.getErr = errors.New("db unavailable")
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		_, err := uc.GetRule(context.Background(), "tn_1", "rule_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestAssuranceRuleUsecase_ActivateRule(t *testing.T) {
	t.Run("activates a draft rule", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusDraft, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		err := uc.ActivateRule(context.Background(), "tn_1", "rule_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ruleRepo.rules["rule_1"].Status != domain.RuleStatusActive {
			t.Errorf("expected status %s, got %s", domain.RuleStatusActive, ruleRepo.rules["rule_1"].Status)
		}
		if len(outboxRepo.messages) != 1 || outboxRepo.messages[0].EventType != "assurance.rule.activated.v1" {
			t.Errorf("expected assurance.rule.activated.v1 outbox event")
		}
	})

	t.Run("errors when rule does not exist", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ActivateRule(context.Background(), "tn_1", "does_not_exist", "user_1")
		if !errors.Is(err, domain.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})

	t.Run("illegal transition is rejected without persisting or publishing", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusArchived, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		err := uc.ActivateRule(context.Background(), "tn_1", "rule_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRuleState) {
			t.Fatalf("expected ErrInvalidRuleState, got %v", err)
		}
		if ruleRepo.updateCalls != 0 {
			t.Errorf("expected no update call on illegal transition, got %d", ruleRepo.updateCalls)
		}
		if len(outboxRepo.messages) != 0 {
			t.Errorf("expected no outbox event on illegal transition")
		}
	})
}

func TestAssuranceRuleUsecase_DisableRule(t *testing.T) {
	t.Run("disables an active rule", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusActive, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		err := uc.DisableRule(context.Background(), "tn_1", "rule_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ruleRepo.rules["rule_1"].Status != domain.RuleStatusDisabled {
			t.Errorf("expected status %s, got %s", domain.RuleStatusDisabled, ruleRepo.rules["rule_1"].Status)
		}
	})

	t.Run("cannot disable a draft rule", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusDraft, Version: 1}
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.DisableRule(context.Background(), "tn_1", "rule_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRuleState) {
			t.Fatalf("expected ErrInvalidRuleState, got %v", err)
		}
	})
}

func TestAssuranceRuleUsecase_ArchiveRule(t *testing.T) {
	t.Run("archives a draft rule", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusDraft, Version: 1}
		outboxRepo := &fakeOutboxRepo{}
		uc := NewAssuranceRuleUsecase(ruleRepo, outboxRepo, &fakeTxManager{})

		err := uc.ArchiveRule(context.Background(), "tn_1", "rule_1", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ruleRepo.rules["rule_1"].Status != domain.RuleStatusArchived {
			t.Errorf("expected status %s, got %s", domain.RuleStatusArchived, ruleRepo.rules["rule_1"].Status)
		}
	})

	t.Run("cannot archive an active rule", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusActive, Version: 1}
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ArchiveRule(context.Background(), "tn_1", "rule_1", "user_1")
		if !errors.Is(err, domain.ErrInvalidRuleState) {
			t.Fatalf("expected ErrInvalidRuleState, got %v", err)
		}
	})

	t.Run("errors when rule does not exist", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.ArchiveRule(context.Background(), "tn_1", "does_not_exist", "user_1")
		if !errors.Is(err, domain.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})
}

func TestAssuranceRuleUsecase_UpdateRuleConfig(t *testing.T) {
	t.Run("updates config on a draft rule", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{
			ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusDraft, Version: 1,
			RuleType: domain.RuleTypeCompleteness,
		}
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdateRuleConfig(context.Background(), "tn_1", "rule_1", "new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ruleRepo.rules["rule_1"].Name != "new name" {
			t.Errorf("expected name updated, got %s", ruleRepo.rules["rule_1"].Name)
		}
		if ruleRepo.updateCalls != 1 {
			t.Errorf("expected 1 update call, got %d", ruleRepo.updateCalls)
		}
	})

	t.Run("rejects update on an active rule and does not persist", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		ruleRepo.rules["rule_1"] = &domain.AssuranceRule{
			ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusActive, Version: 1, Name: "orig",
		}
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdateRuleConfig(context.Background(), "tn_1", "rule_1", "new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, domain.ErrRuleNotEditable) {
			t.Fatalf("expected ErrRuleNotEditable, got %v", err)
		}
		if ruleRepo.updateCalls != 0 {
			t.Errorf("expected no update call on rejected edit, got %d", ruleRepo.updateCalls)
		}
		if ruleRepo.rules["rule_1"].Name != "orig" {
			t.Errorf("expected no mutation on rejected edit, got name=%s", ruleRepo.rules["rule_1"].Name)
		}
	})

	t.Run("errors when rule does not exist", func(t *testing.T) {
		ruleRepo := newFakeRuleRepo()
		uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

		err := uc.UpdateRuleConfig(context.Background(), "tn_1", "does_not_exist", "new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, domain.ErrRuleNotFound) {
			t.Fatalf("expected ErrRuleNotFound, got %v", err)
		}
	})
}

func TestAssuranceRuleUsecase_ListMethods(t *testing.T) {
	ruleRepo := newFakeRuleRepo()
	ruleRepo.rules["rule_1"] = &domain.AssuranceRule{ID: "rule_1", TenantID: "tn_1", Status: domain.RuleStatusActive, ApplicableRunType: "USAGE_TO_RATING"}
	ruleRepo.rules["rule_2"] = &domain.AssuranceRule{ID: "rule_2", TenantID: "tn_1", Status: domain.RuleStatusDraft, ApplicableRunType: "RATING_TO_BILLING"}
	ruleRepo.rules["rule_3"] = &domain.AssuranceRule{ID: "rule_3", TenantID: "tn_2", Status: domain.RuleStatusActive, ApplicableRunType: "USAGE_TO_RATING"}
	uc := NewAssuranceRuleUsecase(ruleRepo, &fakeOutboxRepo{}, &fakeTxManager{})

	t.Run("ListRules scopes by tenant", func(t *testing.T) {
		got, _, err := uc.ListRules(context.Background(), "tn_1", 10, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 rules for tn_1, got %d", len(got))
		}
	})

	t.Run("ListActiveRules only returns ACTIVE rules for the tenant", func(t *testing.T) {
		got, err := uc.ListActiveRules(context.Background(), "tn_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].ID != "rule_1" {
			t.Fatalf("expected only rule_1, got %+v", got)
		}
	})

	t.Run("ListRulesByRunType scopes by tenant and run type", func(t *testing.T) {
		got, err := uc.ListRulesByRunType(context.Background(), "tn_1", "USAGE_TO_RATING")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].ID != "rule_1" {
			t.Fatalf("expected only rule_1, got %+v", got)
		}
	})
}
