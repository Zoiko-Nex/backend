package fraudrule

import (
	"context"
	"errors"
	"time"
)

// ─── Fraud Rule Aggregate ───────────────────────────────────────────────────
// Domain 16: Fraud & Risk — Class B (Operational Truth)
// Configurable fraud detection rules managed per tenant.
// State-machine controlled lifecycle: DRAFT → ACTIVE → DISABLED → ARCHIVED

// Domain Errors
var (
	ErrInvalidRuleState    = errors.New("invalid fraud rule state transition")
	ErrRuleNotFound        = errors.New("fraud rule not found")
	ErrInvalidRuleType     = errors.New("invalid fraud rule type")
	ErrMissingRuleName     = errors.New("rule name is required")
	ErrMissingTenantID     = errors.New("tenant ID is required")
	ErrMissingRuleConfig   = errors.New("rule configuration is required")
	ErrRuleNotEditable     = errors.New("rule can only be edited when in DRAFT or DISABLED state")
	ErrImmutableRuleID     = errors.New("fraud rule ID is strictly immutable")
)

// ─── Rule Type Constants ────────────────────────────────────────────────────

const (
	RuleTypeVelocity  = "VELOCITY"   // Detects rapid repetitive actions
	RuleTypeThreshold = "THRESHOLD"  // Detects values exceeding limits
	RuleTypePattern   = "PATTERN"    // Detects known fraud patterns
	RuleTypeGeofence  = "GEOFENCE"   // Detects geographic anomalies
	RuleTypeBlacklist = "BLACKLIST"  // Matches against known bad actors
)

// ValidRuleTypes is the set of allowed rule type values.
var ValidRuleTypes = map[string]bool{
	RuleTypeVelocity:  true,
	RuleTypeThreshold: true,
	RuleTypePattern:   true,
	RuleTypeGeofence:  true,
	RuleTypeBlacklist: true,
}

// ─── Rule State Machine ─────────────────────────────────────────────────────
// Lifecycle: DRAFT → ACTIVE → DISABLED → ARCHIVED
//
// DRAFT    : Rule is being configured, not yet evaluating signals.
// ACTIVE   : Rule is actively evaluating incoming signals.
// DISABLED : Rule is temporarily paused but can be re-activated.
// ARCHIVED : Rule is permanently retired and cannot be reactivated.

const (
	RuleStatusDraft    = "DRAFT"
	RuleStatusActive   = "ACTIVE"
	RuleStatusDisabled = "DISABLED"
	RuleStatusArchived = "ARCHIVED"
)

// allowedRuleTransitions defines the legal rule state transitions.
var allowedRuleTransitions = map[string][]string{
	RuleStatusDraft:    {RuleStatusActive, RuleStatusArchived},
	RuleStatusActive:   {RuleStatusDisabled},
	RuleStatusDisabled: {RuleStatusActive, RuleStatusArchived},
	// RuleStatusArchived is terminal.
}

// ─── Fraud Rule Struct ──────────────────────────────────────────────────────

// FraudRule represents a configurable detection rule within a tenant.
type FraudRule struct {
	ID                  string    `json:"id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	DataResidencyRegion string    `json:"data_residency_region"`

	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	RuleType    string `json:"rule_type"`
	Status      string `json:"status"`

	// Rule configuration (JSONB) — the specific parameters for this rule type.
	// For VELOCITY: {"entity": "subscriber", "action": "call", "max_count": 100, "window_seconds": 3600}
	// For THRESHOLD: {"metric": "usage_amount", "max_value": 50000, "currency": "USD"}
	// For PATTERN: {"pattern_id": "sim_swap_burst", "match_conditions": [...]}
	// For GEOFENCE: {"allowed_countries": ["US","CA"], "alert_on_mismatch": true}
	// For BLACKLIST: {"list_type": "IMEI", "source": "external_feed"}
	ConfigJSON string `json:"config_json"`

	// Scoring output — what score this rule produces when it triggers
	OutputScore int    `json:"output_score"`
	OutputType  string `json:"output_type"` // Signal type produced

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

// RuleEvent represents a domain event produced by rule state transitions.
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

// Validate checks structural invariants of a FraudRule.
func (r *FraudRule) Validate() error {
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
	if r.OutputScore < 0 || r.OutputScore > 100 {
		return errors.New("output score must be between 0 and 100")
	}
	return nil
}

// canRuleTransition checks whether a rule state transition is legal.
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

// Create initialises a new fraud rule in the DRAFT state.
func (r *FraudRule) Create(id, tenantID, brandID, name, description, ruleType, configJSON, outputType string, outputScore int, createdBy string) (*RuleEvent, error) {
	r.ID = id
	r.TenantID = tenantID
	r.BrandID = brandID
	r.Name = name
	r.Description = description
	r.RuleType = ruleType
	r.ConfigJSON = configJSON
	r.OutputType = outputType
	r.OutputScore = outputScore
	r.Status = RuleStatusDraft
	r.Version = 1
	r.CreatedAt = time.Now().UTC()
	r.CreatedBy = createdBy
	r.UpdatedAt = r.CreatedAt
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

// Activate transitions the rule from DRAFT or DISABLED to ACTIVE.
func (r *FraudRule) Activate(updatedBy string) (*RuleEvent, error) {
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

// Disable transitions the rule from ACTIVE to DISABLED.
func (r *FraudRule) Disable(updatedBy string) (*RuleEvent, error) {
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

// Archive transitions the rule to ARCHIVED (terminal).
func (r *FraudRule) Archive(updatedBy string) (*RuleEvent, error) {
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

// UpdateConfig modifies rule parameters. Only allowed in DRAFT or DISABLED state.
func (r *FraudRule) UpdateConfig(name, description, configJSON, outputType string, outputScore int, updatedBy string) error {
	if r.DeletedAt != nil {
		return errors.New("cannot update a deleted rule")
	}
	if r.Status != RuleStatusDraft && r.Status != RuleStatusDisabled {
		return ErrRuleNotEditable
	}

	r.Name = name
	r.Description = description
	r.ConfigJSON = configJSON
	r.OutputType = outputType
	r.OutputScore = outputScore
	r.UpdatedBy = updatedBy
	r.UpdatedAt = time.Now().UTC()

	return r.Validate()
}

// ─── Repository Interface ───────────────────────────────────────────────────

// FraudRuleRepository defines persistence operations for FraudRule aggregates.
type FraudRuleRepository interface {
	Create(ctx context.Context, rule *FraudRule) error
	GetByID(ctx context.Context, tenantID, id string) (*FraudRule, error)
	Update(ctx context.Context, rule *FraudRule) error
	ListActive(ctx context.Context, tenantID string) ([]FraudRule, error)
	ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]FraudRule, string, error)
}
