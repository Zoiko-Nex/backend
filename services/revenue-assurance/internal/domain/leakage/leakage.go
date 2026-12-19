package leakage

import (
	"errors"
	"time"
)

// ─── Leakage Case Aggregate ────────────────────────────────────────────────
// Domain 14: Revenue Assurance — Class B (Operational Truth)
// State-machine controlled. Soft delete only.
//
// Leakage cases represent revenue leakage detected during reconciliation.
// RA detects leakage (missing/incorrect data); Fraud detects abuse (P1-9).
// RA is read-only against other domains — it stores foreign references only.
//
// Money is stored as minor_units (BIGINT) + currency_code (CHAR 3) per ZN-ADR-011.

// ─── Domain Errors ──────────────────────────────────────────────────────────

var (
	ErrInvalidCaseState   = errors.New("invalid leakage case state transition")
	ErrCaseNotFound       = errors.New("leakage case not found")
	ErrInvalidLeakageType = errors.New("invalid leakage type")
	ErrInvalidSeverity    = errors.New("invalid severity level")
	ErrMissingTenantID    = errors.New("tenant ID is required")
	ErrMissingRunID       = errors.New("reconciliation run ID is required")
	ErrMissingDescription = errors.New("description is required")
	ErrDeletedCase        = errors.New("operation not permitted on a deleted case")
	ErrNegativeAmount     = errors.New("leakage amount cannot be negative")
)

// ─── Leakage Type Constants ─────────────────────────────────────────────────
// Each type identifies which segment of the money trace has a gap.

const (
	LeakageTypeUnratedUsage     = "UNRATED_USAGE"     // Usage exists but no rated charge
	LeakageTypeUninvoicedCharge = "UNINVOICED_CHARGE" // Rated charge exists but not invoiced
	LeakageTypeUnsettledPayment = "UNSETTLED_PAYMENT" // Invoice exists but payment not settled
	LeakageTypeTaxDiscrepancy   = "TAX_DISCREPANCY"   // Tax decision mismatch
	LeakageTypeSettlementGap    = "SETTLEMENT_GAP"    // Payment captured but settlement missing
	LeakageTypeLedgerMismatch   = "LEDGER_MISMATCH"   // Ledger entries don't balance
	LeakageTypeEvidenceMissing  = "EVIDENCE_MISSING"  // Financial action has no evidence record
	// Carrier to billing (MVNO-C business flows section 6).
	LeakageTypeCarrierPlanMismatch = "CARRIER_PLAN_MISMATCH" // Billed on one plan; the carrier has the line on another
	LeakageTypeBilledLineNotLive   = "BILLED_LINE_NOT_LIVE"  // Billed, but the carrier has the line suspended or deactivated
)

// ValidLeakageTypes is the set of allowed leakage type values.
var ValidLeakageTypes = map[string]bool{
	LeakageTypeUnratedUsage:        true,
	LeakageTypeUninvoicedCharge:    true,
	LeakageTypeUnsettledPayment:    true,
	LeakageTypeTaxDiscrepancy:      true,
	LeakageTypeSettlementGap:       true,
	LeakageTypeLedgerMismatch:      true,
	LeakageTypeEvidenceMissing:     true,
	LeakageTypeCarrierPlanMismatch: true,
	LeakageTypeBilledLineNotLive:   true,
}

// ─── Severity Constants ─────────────────────────────────────────────────────

const (
	SeverityCritical = "CRITICAL"
	SeverityHigh     = "HIGH"
	SeverityMedium   = "MEDIUM"
	SeverityLow      = "LOW"
)

// ValidSeverities is the set of allowed severity values.
var ValidSeverities = map[string]bool{
	SeverityCritical: true,
	SeverityHigh:     true,
	SeverityMedium:   true,
	SeverityLow:      true,
}

// ─── State Machine Constants ────────────────────────────────────────────────
// Leakage case lifecycle:
//   OPEN → UNDER_INVESTIGATION → RESOLVED / WRITTEN_OFF / FALSE_POSITIVE
//
// OPEN                : Case opened by reconciliation run.
// UNDER_INVESTIGATION : Assigned analyst is investigating.
// RESOLVED            : Leakage confirmed and corrective action taken.
// WRITTEN_OFF         : Business decision to accept the leakage.
// FALSE_POSITIVE      : Leakage was not real (data timing, reconciliation artefact).

const (
	StatusOpen               = "OPEN"
	StatusUnderInvestigation = "UNDER_INVESTIGATION"
	StatusResolved           = "RESOLVED"
	StatusWrittenOff         = "WRITTEN_OFF"
	StatusFalsePositive      = "FALSE_POSITIVE"
)

// allowedTransitions defines the legal leakage case state transitions.
var allowedTransitions = map[string][]string{
	StatusOpen:               {StatusUnderInvestigation, StatusResolved, StatusWrittenOff, StatusFalsePositive},
	StatusUnderInvestigation: {StatusResolved, StatusWrittenOff, StatusFalsePositive},
	// RESOLVED, WRITTEN_OFF, FALSE_POSITIVE are terminal.
}

// ─── Domain Events ──────────────────────────────────────────────────────────

// CaseEvent represents a domain event produced by leakage case state transitions.
type CaseEvent struct {
	CaseID                  string    `json:"case_id"`
	TenantID                string    `json:"tenant_id"`
	EventType               string    `json:"event_type"`
	PreviousState           string    `json:"previous_state,omitempty"`
	NewState                string    `json:"new_state"`
	LeakageType             string    `json:"leakage_type"`
	Severity                string    `json:"severity"`
	LeakageAmountMinorUnits *int64    `json:"leakage_amount_minor_units,omitempty"`
	CurrencyCode            string    `json:"currency_code,omitempty"`
	RunID                   string    `json:"run_id,omitempty"`
	Reason                  string    `json:"reason,omitempty"`
	Timestamp               time.Time `json:"timestamp"`
}

// ─── LeakageCase Struct ─────────────────────────────────────────────────────

// LeakageCase represents a detected revenue leakage from a reconciliation run.
type LeakageCase struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	CountryCode         string `json:"country_code"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`

	RunID       string `json:"run_id"` // Reference to the reconciliation run that found this
	LeakageType string `json:"leakage_type"`
	Severity    string `json:"severity"`
	Status      string `json:"status"`

	// Source reference — cross-domain foreign key (read-only reference)
	// RA never writes to these aggregates, only stores their IDs for tracing.
	SourceAggregateType string `json:"source_aggregate_type,omitempty"`
	SourceAggregateID   string `json:"source_aggregate_id,omitempty"`

	Description string `json:"description"`

	// Financial impact — exact money per ZN-ADR-011
	// Uses integer minor units (e.g., cents) + ISO 4217 currency code.
	// NULL if the leakage is purely a count discrepancy.
	LeakageAmountMinorUnits *int64 `json:"leakage_amount_minor_units,omitempty"`
	CurrencyCode            string `json:"currency_code,omitempty"`

	ResolutionNotes string `json:"resolution_notes,omitempty"`
	AssignedTo      string `json:"assigned_to,omitempty"`

	// Tracing (mandatory schema baseline — Appendix A)
	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	SourceSystem  string `json:"source_system,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	// Lifecycle
	Version    int        `json:"version"`
	DetectedAt time.Time  `json:"detected_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  string     `json:"created_by,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
	UpdatedBy  string     `json:"updated_by,omitempty"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"` // Soft delete only (Class B)
	DeletedBy  string     `json:"deleted_by,omitempty"`
}

// ─── Validation ─────────────────────────────────────────────────────────────

// Validate checks structural invariants of a LeakageCase.
func (lc *LeakageCase) Validate() error {
	if lc.TenantID == "" {
		return ErrMissingTenantID
	}
	if lc.RunID == "" {
		return ErrMissingRunID
	}
	if !ValidLeakageTypes[lc.LeakageType] {
		return ErrInvalidLeakageType
	}
	if !ValidSeverities[lc.Severity] {
		return ErrInvalidSeverity
	}
	if lc.Description == "" {
		return ErrMissingDescription
	}
	if lc.LeakageAmountMinorUnits != nil && *lc.LeakageAmountMinorUnits < 0 {
		return ErrNegativeAmount
	}
	return nil
}

// canCaseTransition checks whether a leakage case state transition is legal.
func canCaseTransition(from, to string) bool {
	targets, ok := allowedTransitions[from]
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

// ─── Severity Derivation ────────────────────────────────────────────────────

// DeriveSeverity calculates severity from leakage amount (minor units).
func DeriveSeverity(amountMinorUnits *int64) string {
	if amountMinorUnits == nil {
		return SeverityLow
	}
	amount := *amountMinorUnits
	switch {
	case amount >= 10000000: // >= 100,000.00 in minor units
		return SeverityCritical
	case amount >= 1000000: // >= 10,000.00
		return SeverityHigh
	case amount >= 100000: // >= 1,000.00
		return SeverityMedium
	default:
		return SeverityLow
	}
}

// ─── State Machine Transitions ──────────────────────────────────────────────

// Open initialises a new leakage case in the OPEN state.
func (lc *LeakageCase) Open(id, tenantID, brandID, runID, leakageType, severity, description string, amountMinorUnits *int64, currencyCode, sourceAggType, sourceAggID, createdBy string) (*CaseEvent, error) {
	lc.ID = id
	lc.TenantID = tenantID
	lc.BrandID = brandID
	lc.RunID = runID
	lc.LeakageType = leakageType
	lc.Severity = severity
	lc.Description = description
	lc.LeakageAmountMinorUnits = amountMinorUnits
	lc.CurrencyCode = currencyCode
	lc.SourceAggregateType = sourceAggType
	lc.SourceAggregateID = sourceAggID
	lc.Status = StatusOpen
	lc.Version = 1
	now := time.Now().UTC()
	lc.DetectedAt = now
	lc.CreatedAt = now
	lc.CreatedBy = createdBy
	lc.UpdatedAt = now
	lc.UpdatedBy = createdBy
	lc.DataResidencyRegion = "us-east-1"

	if err := lc.Validate(); err != nil {
		return nil, err
	}

	return &CaseEvent{
		CaseID:                  lc.ID,
		TenantID:                lc.TenantID,
		EventType:               "LeakageCaseOpened",
		NewState:                StatusOpen,
		LeakageType:             lc.LeakageType,
		Severity:                lc.Severity,
		LeakageAmountMinorUnits: lc.LeakageAmountMinorUnits,
		CurrencyCode:            lc.CurrencyCode,
		RunID:                   lc.RunID,
		Timestamp:               lc.CreatedAt,
	}, nil
}

// Investigate transitions the case to UNDER_INVESTIGATION.
func (lc *LeakageCase) Investigate(assignedTo, updatedBy string) (*CaseEvent, error) {
	if lc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canCaseTransition(lc.Status, StatusUnderInvestigation) {
		return nil, ErrInvalidCaseState
	}

	previousState := lc.Status
	lc.Status = StatusUnderInvestigation
	lc.AssignedTo = assignedTo
	lc.UpdatedBy = updatedBy
	lc.UpdatedAt = time.Now().UTC()

	return &CaseEvent{
		CaseID:        lc.ID,
		TenantID:      lc.TenantID,
		EventType:     "LeakageCaseInvestigating",
		PreviousState: previousState,
		NewState:      StatusUnderInvestigation,
		LeakageType:   lc.LeakageType,
		Severity:      lc.Severity,
		Timestamp:     lc.UpdatedAt,
	}, nil
}

// Resolve transitions the case to RESOLVED.
func (lc *LeakageCase) Resolve(resolutionNotes, updatedBy string) (*CaseEvent, error) {
	if lc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canCaseTransition(lc.Status, StatusResolved) {
		return nil, ErrInvalidCaseState
	}

	previousState := lc.Status
	lc.Status = StatusResolved
	lc.ResolutionNotes = resolutionNotes
	lc.UpdatedBy = updatedBy
	now := time.Now().UTC()
	lc.UpdatedAt = now
	lc.ResolvedAt = &now

	return &CaseEvent{
		CaseID:        lc.ID,
		TenantID:      lc.TenantID,
		EventType:     "LeakageCaseResolved",
		PreviousState: previousState,
		NewState:      StatusResolved,
		LeakageType:   lc.LeakageType,
		Severity:      lc.Severity,
		Reason:        resolutionNotes,
		Timestamp:     lc.UpdatedAt,
	}, nil
}

// WriteOff transitions the case to WRITTEN_OFF (business decision to accept).
func (lc *LeakageCase) WriteOff(reason, updatedBy string) (*CaseEvent, error) {
	if lc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canCaseTransition(lc.Status, StatusWrittenOff) {
		return nil, ErrInvalidCaseState
	}

	previousState := lc.Status
	lc.Status = StatusWrittenOff
	lc.ResolutionNotes = reason
	lc.UpdatedBy = updatedBy
	now := time.Now().UTC()
	lc.UpdatedAt = now
	lc.ResolvedAt = &now

	return &CaseEvent{
		CaseID:                  lc.ID,
		TenantID:                lc.TenantID,
		EventType:               "LeakageCaseWrittenOff",
		PreviousState:           previousState,
		NewState:                StatusWrittenOff,
		LeakageType:             lc.LeakageType,
		Severity:                lc.Severity,
		LeakageAmountMinorUnits: lc.LeakageAmountMinorUnits,
		CurrencyCode:            lc.CurrencyCode,
		Reason:                  reason,
		Timestamp:               lc.UpdatedAt,
	}, nil
}

// MarkFalsePositive transitions the case to FALSE_POSITIVE.
func (lc *LeakageCase) MarkFalsePositive(reason, updatedBy string) (*CaseEvent, error) {
	if lc.DeletedAt != nil {
		return nil, ErrDeletedCase
	}
	if !canCaseTransition(lc.Status, StatusFalsePositive) {
		return nil, ErrInvalidCaseState
	}

	previousState := lc.Status
	lc.Status = StatusFalsePositive
	lc.ResolutionNotes = reason
	lc.UpdatedBy = updatedBy
	now := time.Now().UTC()
	lc.UpdatedAt = now
	lc.ResolvedAt = &now

	return &CaseEvent{
		CaseID:        lc.ID,
		TenantID:      lc.TenantID,
		EventType:     "LeakageCaseMarkedFalsePositive",
		PreviousState: previousState,
		NewState:      StatusFalsePositive,
		LeakageType:   lc.LeakageType,
		Severity:      lc.Severity,
		Reason:        reason,
		Timestamp:     lc.UpdatedAt,
	}, nil
}
