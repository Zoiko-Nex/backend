package rule

import (
	"errors"
	"testing"
)

func TestAssuranceRule_Create(t *testing.T) {
	t.Run("creates a valid rule in DRAFT state", func(t *testing.T) {
		r := &AssuranceRule{}
		event, err := r.Create("rule_1", "tn_1", "brand_1", "usage completeness", "desc", RuleTypeCompleteness, `{"source_domain":"usage"}`, "USAGE_TO_RATING", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Status != RuleStatusDraft {
			t.Errorf("expected status %s, got %s", RuleStatusDraft, r.Status)
		}
		if r.Version != 1 {
			t.Errorf("expected version 1, got %d", r.Version)
		}
		if event.EventType != "RuleCreated" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		r := &AssuranceRule{}
		_, err := r.Create("rule_1", "", "brand_1", "name", "desc", RuleTypeCompleteness, `{}`, "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing name", func(t *testing.T) {
		r := &AssuranceRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "", "desc", RuleTypeCompleteness, `{}`, "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, ErrMissingRuleName) {
			t.Fatalf("expected ErrMissingRuleName, got %v", err)
		}
	})

	t.Run("rejects invalid rule type", func(t *testing.T) {
		r := &AssuranceRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "name", "desc", "NOT_A_TYPE", `{}`, "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, ErrInvalidRuleType) {
			t.Fatalf("expected ErrInvalidRuleType, got %v", err)
		}
	})

	t.Run("rejects missing rule config", func(t *testing.T) {
		r := &AssuranceRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "name", "desc", RuleTypeCompleteness, "", "USAGE_TO_RATING", "user_1")
		if !errors.Is(err, ErrMissingRuleConfig) {
			t.Fatalf("expected ErrMissingRuleConfig, got %v", err)
		}
	})
}

func TestAssuranceRule_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		deleted bool
		action  func(r *AssuranceRule) (*RuleEvent, error)
		wantTo  string
		wantErr error
	}{
		{"activate from draft", RuleStatusDraft, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Activate("u") }, RuleStatusActive, nil},
		{"activate from disabled", RuleStatusDisabled, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Activate("u") }, RuleStatusActive, nil},
		{"activate from archived fails (terminal)", RuleStatusArchived, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Activate("u") }, "", ErrInvalidRuleState},
		{"activate from active fails (already active)", RuleStatusActive, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Activate("u") }, "", ErrInvalidRuleState},
		{"disable from active", RuleStatusActive, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Disable("u") }, RuleStatusDisabled, nil},
		{"disable from draft fails", RuleStatusDraft, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Disable("u") }, "", ErrInvalidRuleState},
		{"archive from draft", RuleStatusDraft, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Archive("u") }, RuleStatusArchived, nil},
		{"archive from disabled", RuleStatusDisabled, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Archive("u") }, RuleStatusArchived, nil},
		{"archive from active fails", RuleStatusActive, false, func(r *AssuranceRule) (*RuleEvent, error) { return r.Archive("u") }, "", ErrInvalidRuleState},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &AssuranceRule{Status: tt.from, Version: 1}
			event, err := tt.action(r)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, r.Status)
			}
			if event == nil {
				t.Fatalf("expected non-nil event")
			}
			if event.PreviousState != tt.from {
				t.Errorf("expected previous state %s, got %s", tt.from, event.PreviousState)
			}
		})
	}

	t.Run("activate on deleted rule fails with plain error", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusDraft, Version: 1}
		now := r.CreatedAt
		r.DeletedAt = &now
		_, err := r.Activate("u")
		if err == nil {
			t.Fatalf("expected error")
		}
	})

	t.Run("disable on deleted rule fails with plain error", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusActive, Version: 1}
		now := r.CreatedAt
		r.DeletedAt = &now
		_, err := r.Disable("u")
		if err == nil {
			t.Fatalf("expected error")
		}
	})

	t.Run("archive on deleted rule fails with plain error", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusDraft, Version: 1}
		now := r.CreatedAt
		r.DeletedAt = &now
		_, err := r.Archive("u")
		if err == nil {
			t.Fatalf("expected error")
		}
	})
}

func TestAssuranceRule_UpdateConfig(t *testing.T) {
	t.Run("updates config while in DRAFT", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusDraft, Version: 1, TenantID: "tn_1", RuleType: RuleTypeCompleteness}
		err := r.UpdateConfig("new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r.Name != "new name" || r.ConfigJSON != `{"a":1}` {
			t.Errorf("config not updated: %+v", r)
		}
	})

	t.Run("updates config while DISABLED", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusDisabled, Version: 1, TenantID: "tn_1", RuleType: RuleTypeCompleteness}
		err := r.UpdateConfig("new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "u")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("rejects update while ACTIVE", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusActive, Version: 1, Name: "orig"}
		err := r.UpdateConfig("new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "u")
		if !errors.Is(err, ErrRuleNotEditable) {
			t.Fatalf("expected ErrRuleNotEditable, got %v", err)
		}
		if r.Name != "orig" {
			t.Errorf("expected no mutation on rejected update, got name=%s", r.Name)
		}
	})

	t.Run("rejects update while ARCHIVED", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusArchived, Version: 1, Name: "orig"}
		err := r.UpdateConfig("new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "u")
		if !errors.Is(err, ErrRuleNotEditable) {
			t.Fatalf("expected ErrRuleNotEditable, got %v", err)
		}
	})

	t.Run("rejects update on deleted rule", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusDraft, Version: 1}
		now := r.CreatedAt
		r.DeletedAt = &now
		err := r.UpdateConfig("new name", "new desc", `{"a":1}`, "USAGE_TO_RATING", "u")
		if err == nil {
			t.Fatalf("expected error")
		}
	})

	t.Run("propagates validation failure from Validate (empty config after update)", func(t *testing.T) {
		r := &AssuranceRule{Status: RuleStatusDraft, Version: 1, TenantID: "tn_1", RuleType: RuleTypeCompleteness}
		err := r.UpdateConfig("name", "desc", "", "USAGE_TO_RATING", "u")
		if !errors.Is(err, ErrMissingRuleConfig) {
			t.Fatalf("expected ErrMissingRuleConfig, got %v", err)
		}
	})
}
