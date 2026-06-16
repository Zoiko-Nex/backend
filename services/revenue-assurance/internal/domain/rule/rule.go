package rule

import (
	"context"
	"errors"
	"time"
)

// ─── Assurance Rule Aggregate ───────────────────────────────────────────────
// Domain 14: Revenue Assurance — Class B (Operational Truth)
// Configurable reconciliation rules managed per tenant.
// State-machine controlled lifecycle: DRAFT → ACTIVE → DISABLED → ARCHIVED

// Domain Errors
var (
	ErrInvalidRuleState  = errors.New("invalid assurance rule state transition")
	ErrRuleNotFound      = errors.New("assurance rule not found")
	ErrInvalidRuleType   = errors.New("invalid assurance rule type")
	ErrMissingRuleName   = errors.New("rule name is required")
	ErrMissingTenantID   = errors.New("tenant ID is required")
	ErrMissingRuleConfig = errors.New("rule configuration is required")
	ErrRuleNotEditable   = errors.New("rule can only be edited when in DRAFT or DISABLED state")
)

// ─── Rule Type Constants ────────────────────────────────────────────────────

const (
	RuleTypeCompleteness = "COMPLETENESS" // Checks all records exist in both systems
	RuleTypeAccuracy     = "ACCURACY"     // Checks amounts/values match between systems
	RuleTypeTimeliness   = "TIMELINESS"   // Checks processing happened within SLA
	RuleTypeThreshold    = "THRESHOLD"    // Checks values don't exceed configured limits
	RuleTypePattern      = "PATTERN"      // Detects known leakage patterns
)

// ValidRuleTypes is the set of allowed rule type values.
var ValidRuleTypes = map[string]bool{
	RuleTypeCompleteness: true,
	RuleTypeAccuracy:     true,
	RuleTypeTimeliness:   true,
	RuleTypeThreshold:    true,
	RuleTypePattern:      true,
}

// ─── Rule State Machine ─────────────────────────────────────────────────────

const (
	RuleStatusDraft    = "DRAFT"
	RuleStatusActive   = "ACTIVE"
	RuleStatusDisabled = "DISABLED"
	RuleStatusArchived = "ARCHIVED"
)

var allowedRuleTransitions = map[string][]string{
	RuleStatusDraft:    {RuleStatusActive, RuleStatusArchived},
	RuleStatusActive:   {RuleStatusDisabled},
	RuleStatusDisabled: {RuleStatusActive, RuleStatusArchived},
}

// ─── AssuranceRule Struct ───────────────────────────────────────────────────

// AssuranceRule represents a configurable reconciliation rule within a tenant.
type AssuranceRule struct {
	ID                  string    `json:"id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	DataResidencyRegion string    `json:"data_residency_region"`

	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	RuleType    string `json:"rule_type"`
	Status      string `json:"status"`

	// Rule configuration (JSONB) — specifies which domains/aggregates to reconcile
	// and tolerance thresholds.
	// COMPLETENESS: {"source_domain": "usage", "target_domain": "rating", "match_field": "usage_record_id"}
	// ACCURACY: {"source_field": "rated_amount", "target_field": "invoiced_amount", "tolerance_minor_units": 100}
	// TIMELINESS: {"max_processing_seconds": 3600, "source_domain": "usage", "target_domain": "rating"}
	// THRESHOLD: {"metric": "daily_leakage_amount", "max_value_minor_units": 5000000, "currency_code": "USD"}
	// PATTERN: {"pattern_id": "duplicate_charge", "match_conditions": [...]}
	ConfigJSON string `json:"config_json"`

	// Which reconciliation run types this rule applies to
	ApplicableRunType string `json:"applicable_run_type"` // e.g., USAGE_TO_RATING

	// Tracing
	CorrelationID string `json:"correlation_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	// Lifecycle
	Version   int        `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	CreatedBy string     `json:"created_by,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	DeletedBy string     `json:"deleted_by,omitempty"`
}

// ─── Domain Events ──────────────────────────────────────────────────────────

type RuleEvent struct {
	RuleID        string    `json:"rule_id"`
	TenantID      string    `json:"tenant_id"`
	EventType     string    `json:"event_type"`
	PreviousState string    `json:"previous_state,omitempty"`
	NewState      string    `json:"new_state"`
	RuleType      string    `json:"rule_type"`
	Timestamp     time.Time `json:"timestamp"`
}

// ─── Validation ─────────────────────────────────────────────────────────────

func (r *AssuranceRule) Validate() error {
	if r.TenantID == "" {
		return ErrMissingTenantID
	}
	if r.Name == "" {
		return ErrMissingRuleName
	}
	if !ValidRuleTypes[r.RuleType] {
		return ErrInvalidRuleType
	}
	if r.ConfigJSON == "" {
		return ErrMissingRuleConfig
	}
	return nil
}

func canRuleTransition(from, to string) bool {
	targets, ok := allowedRuleTransitions[from]
	if !ok {
		return false
	}
	for _, t := range targets {
		if t == to {
			return true
		}
	}
	return false
}

// ─── State Machine Transitions ──────────────────────────────────────────────

func (r *AssuranceRule) Create(id, tenantID, brandID, name, description, ruleType, configJSON, applicableRunType, createdBy string) (*RuleEvent, error) {
	r.ID = id
	r.TenantID = tenantID
	r.BrandID = brandID
	r.Name = name
	r.Description = description
	r.RuleType = ruleType
	r.ConfigJSON = configJSON
	r.ApplicableRunType = applicableRunType
	r.Status = RuleStatusDraft
	r.Version = 1
	now := time.Now().UTC()
	r.CreatedAt = now
	r.CreatedBy = createdBy
	r.UpdatedAt = now
	r.UpdatedBy = createdBy
	r.DataResidencyRegion = "us-east-1"

	if err := r.Validate(); err != nil {
		return nil, err
	}

	return &RuleEvent{
		RuleID:    r.ID,
		TenantID:  r.TenantID,
		EventType: "RuleCreated",
		NewState:  RuleStatusDraft,
		RuleType:  r.RuleType,
		Timestamp: r.CreatedAt,
	}, nil
}

func (r *AssuranceRule) Activate(updatedBy string) (*RuleEvent, error) {
	if r.DeletedAt != nil {
		return nil, errors.New("cannot activate a deleted rule")
	}
	if !canRuleTransition(r.Status, RuleStatusActive) {
		return nil, ErrInvalidRuleState
	}

	previousState := r.Status
	r.Status = RuleStatusActive
	r.UpdatedBy = updatedBy
	r.UpdatedAt = time.Now().UTC()

	return &RuleEvent{
		RuleID:        r.ID,
		TenantID:      r.TenantID,
		EventType:     "RuleActivated",
		PreviousState: previousState,
		NewState:      RuleStatusActive,
		RuleType:      r.RuleType,
		Timestamp:     r.UpdatedAt,
	}, nil
}

func (r *AssuranceRule) Disable(updatedBy string) (*RuleEvent, error) {
	if r.DeletedAt != nil {
		return nil, errors.New("cannot disable a deleted rule")
	}
	if !canRuleTransition(r.Status, RuleStatusDisabled) {
		return nil, ErrInvalidRuleState
	}

	previousState := r.Status
	r.Status = RuleStatusDisabled
	r.UpdatedBy = updatedBy
	r.UpdatedAt = time.Now().UTC()

	return &RuleEvent{
		RuleID:        r.ID,
		TenantID:      r.TenantID,
		EventType:     "RuleDisabled",
		PreviousState: previousState,
		NewState:      RuleStatusDisabled,
		RuleType:      r.RuleType,
		Timestamp:     r.UpdatedAt,
	}, nil
}

func (r *AssuranceRule) Archive(updatedBy string) (*RuleEvent, error) {
	if r.DeletedAt != nil {
		return nil, errors.New("cannot archive a deleted rule")
	}
	if !canRuleTransition(r.Status, RuleStatusArchived) {
		return nil, ErrInvalidRuleState
	}

	previousState := r.Status
	r.Status = RuleStatusArchived
	r.UpdatedBy = updatedBy
	r.UpdatedAt = time.Now().UTC()

	return &RuleEvent{
		RuleID:        r.ID,
		TenantID:      r.TenantID,
		EventType:     "RuleArchived",
		PreviousState: previousState,
		NewState:      RuleStatusArchived,
		RuleType:      r.RuleType,
		Timestamp:     r.UpdatedAt,
	}, nil
}

func (r *AssuranceRule) UpdateConfig(name, description, configJSON, applicableRunType, updatedBy string) error {
	if r.DeletedAt != nil {
		return errors.New("cannot update a deleted rule")
	}
	if r.Status != RuleStatusDraft && r.Status != RuleStatusDisabled {
		return ErrRuleNotEditable
	}

	r.Name = name
	r.Description = description
	r.ConfigJSON = configJSON
	r.ApplicableRunType = applicableRunType
	r.UpdatedBy = updatedBy
	r.UpdatedAt = time.Now().UTC()

	return r.Validate()
}

// ─── Repository Interface ───────────────────────────────────────────────────

type AssuranceRuleRepository interface {
	Create(ctx context.Context, rule *AssuranceRule) error
	GetByID(ctx context.Context, tenantID, id string) (*AssuranceRule, error)
	Update(ctx context.Context, rule *AssuranceRule) error
	ListActive(ctx context.Context, tenantID string) ([]AssuranceRule, error)
	ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]AssuranceRule, string, error)
	ListByRunType(ctx context.Context, tenantID, runType string) ([]AssuranceRule, error)
}
