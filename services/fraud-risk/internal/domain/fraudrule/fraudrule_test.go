package fraudrule

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFraudRule_Create(t *testing.T) {
	t.Run("creates a valid rule in DRAFT state", func(t *testing.T) {
		r := &FraudRule{}
		event, err := r.Create("rule_1", "tn_1", "brand_1", "Velocity Check", "desc", RuleTypeVelocity, `{"max_count":100}`, "VELOCITY_ALERT", 50, "user_1")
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
		r := &FraudRule{}
		_, err := r.Create("rule_1", "", "brand_1", "name", "desc", RuleTypeVelocity, `{}`, "OUT", 50, "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing rule name", func(t *testing.T) {
		r := &FraudRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "", "desc", RuleTypeVelocity, `{}`, "OUT", 50, "user_1")
		if !errors.Is(err, ErrMissingRuleName) {
			t.Fatalf("expected ErrMissingRuleName, got %v", err)
		}
	})

	t.Run("rejects invalid rule type", func(t *testing.T) {
		r := &FraudRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "name", "desc", "NOT_A_TYPE", `{}`, "OUT", 50, "user_1")
		if !errors.Is(err, ErrInvalidRuleType) {
			t.Fatalf("expected ErrInvalidRuleType, got %v", err)
		}
	})

	t.Run("rejects missing config", func(t *testing.T) {
		r := &FraudRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "name", "desc", RuleTypeVelocity, "", "OUT", 50, "user_1")
		if !errors.Is(err, ErrMissingRuleConfig) {
			t.Fatalf("expected ErrMissingRuleConfig, got %v", err)
		}
	})

	t.Run("rejects output score out of range", func(t *testing.T) {
		r := &FraudRule{}
		_, err := r.Create("rule_1", "tn_1", "brand_1", "name", "desc", RuleTypeVelocity, `{}`, "OUT", 101, "user_1")
		if err == nil || !strings.Contains(err.Error(), "output score must be between 0 and 100") {
			t.Fatalf("expected output score range error, got %v", err)
		}
	})
}

func TestFraudRule_Activate(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{RuleStatusDraft, false},
		{RuleStatusDisabled, false},
		{RuleStatusActive, true},
		{RuleStatusArchived, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			r := &FraudRule{Status: tt.from}
			event, err := r.Activate("user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidRuleState) {
					t.Fatalf("expected ErrInvalidRuleState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Status != RuleStatusActive {
				t.Errorf("expected status %s, got %s", RuleStatusActive, r.Status)
			}
			if event.EventType != "RuleActivated" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}

	t.Run("rejects on deleted rule", func(t *testing.T) {
		r := &FraudRule{Status: RuleStatusDraft}
		deletedRule(r)
		_, err := r.Activate("user_1")
		if err == nil || !strings.Contains(err.Error(), "deleted") {
			t.Fatalf("expected deleted rule error, got %v", err)
		}
	})
}

func TestFraudRule_Disable(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{RuleStatusActive, false},
		{RuleStatusDraft, true},
		{RuleStatusDisabled, true},
		{RuleStatusArchived, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			r := &FraudRule{Status: tt.from}
			event, err := r.Disable("user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidRuleState) {
					t.Fatalf("expected ErrInvalidRuleState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Status != RuleStatusDisabled {
				t.Errorf("expected status %s, got %s", RuleStatusDisabled, r.Status)
			}
			if event.EventType != "RuleDisabled" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}
}

func TestFraudRule_Archive(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{RuleStatusDraft, false},
		{RuleStatusDisabled, false},
		{RuleStatusActive, true},
		{RuleStatusArchived, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			r := &FraudRule{Status: tt.from}
			event, err := r.Archive("user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidRuleState) {
					t.Fatalf("expected ErrInvalidRuleState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Status != RuleStatusArchived {
				t.Errorf("expected status %s, got %s", RuleStatusArchived, r.Status)
			}
			if event.EventType != "RuleArchived" {
				t.Errorf("unexpected event type %s", event.EventType)
			}
		})
	}
}

func TestFraudRule_UpdateConfig(t *testing.T) {
	tests := []struct {
		from    string
		wantErr bool
	}{
		{RuleStatusDraft, false},
		{RuleStatusDisabled, false},
		{RuleStatusActive, true},
		{RuleStatusArchived, true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			r := &FraudRule{Status: tt.from, TenantID: "tn_1", RuleType: RuleTypeVelocity}
			err := r.UpdateConfig("new name", "new desc", `{"a":1}`, "OUT", 60, "user_1")
			if tt.wantErr {
				if !errors.Is(err, ErrRuleNotEditable) {
					t.Fatalf("expected ErrRuleNotEditable, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Name != "new name" {
				t.Errorf("expected name to be updated, got %s", r.Name)
			}
			if r.OutputScore != 60 {
				t.Errorf("expected output score 60, got %d", r.OutputScore)
			}
		})
	}

	t.Run("rejects on deleted rule", func(t *testing.T) {
		r := &FraudRule{Status: RuleStatusDraft}
		deletedRule(r)
		err := r.UpdateConfig("n", "d", "{}", "OUT", 1, "user_1")
		if err == nil || !strings.Contains(err.Error(), "deleted") {
			t.Fatalf("expected deleted rule error, got %v", err)
		}
	})

	t.Run("propagates validation failure from Validate", func(t *testing.T) {
		r := &FraudRule{Status: RuleStatusDraft, TenantID: "tn_1", RuleType: RuleTypeVelocity}
		err := r.UpdateConfig("new name", "desc", `{"a":1}`, "OUT", 200, "user_1")
		if err == nil || !strings.Contains(err.Error(), "output score must be between 0 and 100") {
			t.Fatalf("expected output score range error, got %v", err)
		}
	})
}

func TestFraudRule_Validate(t *testing.T) {
	t.Run("valid rule passes", func(t *testing.T) {
		r := &FraudRule{TenantID: "tn_1", Name: "n", RuleType: RuleTypeThreshold, ConfigJSON: "{}", OutputScore: 10}
		if err := r.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("missing tenant ID", func(t *testing.T) {
		r := &FraudRule{Name: "n", RuleType: RuleTypeThreshold, ConfigJSON: "{}"}
		if !errors.Is(r.Validate(), ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID")
		}
	})

	t.Run("missing name", func(t *testing.T) {
		r := &FraudRule{TenantID: "tn_1", RuleType: RuleTypeThreshold, ConfigJSON: "{}"}
		if !errors.Is(r.Validate(), ErrMissingRuleName) {
			t.Fatalf("expected ErrMissingRuleName")
		}
	})

	t.Run("invalid rule type", func(t *testing.T) {
		r := &FraudRule{TenantID: "tn_1", Name: "n", RuleType: "BOGUS", ConfigJSON: "{}"}
		if !errors.Is(r.Validate(), ErrInvalidRuleType) {
			t.Fatalf("expected ErrInvalidRuleType")
		}
	})

	t.Run("missing config", func(t *testing.T) {
		r := &FraudRule{TenantID: "tn_1", Name: "n", RuleType: RuleTypeThreshold}
		if !errors.Is(r.Validate(), ErrMissingRuleConfig) {
			t.Fatalf("expected ErrMissingRuleConfig")
		}
	})
}

// deletedRule marks a rule as deleted for test setup.
func deletedRule(r *FraudRule) {
	now := time.Now().UTC()
	r.DeletedAt = &now
}
