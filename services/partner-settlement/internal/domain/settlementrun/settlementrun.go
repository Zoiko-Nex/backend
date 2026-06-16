package settlementrun

import (
	"errors"
	"time"
)

// ─── Settlement Run Aggregate ───────────────────────────────────────────────
// Domain 11: Partner Settlement — Class B (Operational Truth)
// State-machine controlled. Soft delete only.
//
// A settlement run aggregates partner cost lines for a given period
// into a statement for review and approval.

var (
	ErrInvalidRunState   = errors.New("invalid settlement run state transition")
	ErrRunNotFound       = errors.New("settlement run not found")
	ErrMissingTenantID   = errors.New("tenant ID is required")
	ErrMissingPartnerID  = errors.New("partner ID is required")
	ErrDeletedRun        = errors.New("operation not permitted on a deleted run")
	ErrInvalidPeriod     = errors.New("period_start must be before period_end")
)

// ─── State Machine ──────────────────────────────────────────────────────────
//   DRAFT → CALCULATED → UNDER_REVIEW → APPROVED → SETTLED → DISPUTED
//
//   DRAFT         : Run created, cost lines being accumulated.
//   CALCULATED    : All cost lines summed, statement generated.
//   UNDER_REVIEW  : Statement sent to partner for review.
//   APPROVED      : Both parties approve the statement.
//   SETTLED       : Payment disbursed / received.
//   DISPUTED      : Partner disputes the statement.
//
//   DISPUTED → UNDER_REVIEW (re-review after dispute resolution)

const (
	StatusDraft       = "DRAFT"
	StatusCalculated  = "CALCULATED"
	StatusUnderReview = "UNDER_REVIEW"
	StatusApproved    = "APPROVED"
	StatusSettled     = "SETTLED"
	StatusDisputed    = "DISPUTED"
)

var allowedTransitions = map[string][]string{
	StatusDraft:       {StatusCalculated},
	StatusCalculated:  {StatusUnderReview},
	StatusUnderReview: {StatusApproved, StatusDisputed},
	StatusApproved:    {StatusSettled},
	StatusDisputed:    {StatusUnderReview},
}

// ─── Domain Events ──────────────────────────────────────────────────────────

type RunEvent struct {
	RunID                    string    `json:"run_id"`
	TenantID                 string    `json:"tenant_id"`
	EventType                string    `json:"event_type"`
	PreviousState            string    `json:"previous_state,omitempty"`
	NewState                 string    `json:"new_state"`
	PartnerID                string    `json:"partner_id"`
	TotalCostMinorUnits      int64     `json:"total_cost_minor_units"`
	TotalRevenueMinorUnits   int64     `json:"total_revenue_minor_units"`
	NetSettlementMinorUnits  int64     `json:"net_settlement_minor_units"`
	CurrencyCode             string    `json:"currency_code"`
	Timestamp                time.Time `json:"timestamp"`
}

// ─── SettlementRun Struct ───────────────────────────────────────────────────

type SettlementRun struct {
	ID                  string    `json:"id"`
	TenantID            string    `json:"tenant_id"`
	BrandID             string    `json:"brand_id"`
	CountryCode         string    `json:"country_code"`
	JurisdictionCode    string    `json:"jurisdiction_code"`
	DataResidencyRegion string    `json:"data_residency_region"`

	PartnerID   string `json:"partner_id"`
	PartnerName string `json:"partner_name"`
	Status      string `json:"status"`

	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`

	// Financial summary — exact money per ZN-ADR-011
	TotalCostMinorUnits     int64  `json:"total_cost_minor_units"`
	TotalRevenueMinorUnits  int64  `json:"total_revenue_minor_units"`
	NetSettlementMinorUnits int64  `json:"net_settlement_minor_units"`
	CurrencyCode            string `json:"currency_code"`

	CostLineCount   int    `json:"cost_line_count"`
	StatementRef    string `json:"statement_ref,omitempty"`
	Notes           string `json:"notes,omitempty"`
	DisputeReason   string `json:"dispute_reason,omitempty"`

	// Tracing
	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	SourceSystem  string `json:"source_system,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	// Lifecycle
	Version      int        `json:"version"`
	CalculatedAt *time.Time `json:"calculated_at,omitempty"`
	ApprovedAt   *time.Time `json:"approved_at,omitempty"`
	SettledAt    *time.Time `json:"settled_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	CreatedBy    string     `json:"created_by,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
	UpdatedBy    string     `json:"updated_by,omitempty"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
	DeletedBy    string     `json:"deleted_by,omitempty"`
}

func (sr *SettlementRun) Validate() error {
	if sr.TenantID == "" {
		return ErrMissingTenantID
	}
	if sr.PartnerID == "" {
		return ErrMissingPartnerID
	}
	if !sr.PeriodEnd.IsZero() && !sr.PeriodStart.IsZero() && sr.PeriodStart.After(sr.PeriodEnd) {
		return ErrInvalidPeriod
	}
	return nil
}

func canTransition(from, to string) bool {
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

// ─── State Machine Transitions ──────────────────────────────────────────────

func (sr *SettlementRun) Create(id, tenantID, brandID, partnerID, partnerName, currencyCode string, periodStart, periodEnd time.Time, createdBy string) (*RunEvent, error) {
	sr.ID = id
	sr.TenantID = tenantID
	sr.BrandID = brandID
	sr.PartnerID = partnerID
	sr.PartnerName = partnerName
	sr.CurrencyCode = currencyCode
	sr.PeriodStart = periodStart
	sr.PeriodEnd = periodEnd
	sr.Status = StatusDraft
	sr.Version = 1
	now := time.Now().UTC()
	sr.CreatedAt = now
	sr.CreatedBy = createdBy
	sr.UpdatedAt = now
	sr.UpdatedBy = createdBy
	sr.DataResidencyRegion = "us-east-1"

	if err := sr.Validate(); err != nil {
		return nil, err
	}

	return &RunEvent{
		RunID:        sr.ID,
		TenantID:     sr.TenantID,
		EventType:    "SettlementRunCreated",
		NewState:     StatusDraft,
		PartnerID:    sr.PartnerID,
		CurrencyCode: sr.CurrencyCode,
		Timestamp:    sr.CreatedAt,
	}, nil
}

func (sr *SettlementRun) Calculate(totalCost, totalRevenue, netSettlement int64, costLineCount int, statementRef, updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusCalculated) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusCalculated
	sr.TotalCostMinorUnits = totalCost
	sr.TotalRevenueMinorUnits = totalRevenue
	sr.NetSettlementMinorUnits = netSettlement
	sr.CostLineCount = costLineCount
	sr.StatementRef = statementRef
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.CalculatedAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "SettlementRunCalculated",
		PreviousState:           previousState,
		NewState:                StatusCalculated,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		Timestamp:               sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) SubmitForReview(updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusUnderReview) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusUnderReview
	sr.UpdatedBy = updatedBy
	sr.UpdatedAt = time.Now().UTC()

	return &RunEvent{
		RunID:         sr.ID,
		TenantID:      sr.TenantID,
		EventType:     "SettlementRunSubmittedForReview",
		PreviousState: previousState,
		NewState:      StatusUnderReview,
		PartnerID:     sr.PartnerID,
		CurrencyCode:  sr.CurrencyCode,
		Timestamp:     sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) Approve(updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusApproved) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusApproved
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.ApprovedAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "SettlementRunApproved",
		PreviousState:           previousState,
		NewState:                StatusApproved,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		Timestamp:               sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) Settle(updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusSettled) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusSettled
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.SettledAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "SettlementRunSettled",
		PreviousState:           previousState,
		NewState:                StatusSettled,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		Timestamp:               sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) Dispute(reason, updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusDisputed) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusDisputed
	sr.DisputeReason = reason
	sr.UpdatedBy = updatedBy
	sr.UpdatedAt = time.Now().UTC()

	return &RunEvent{
		RunID:         sr.ID,
		TenantID:      sr.TenantID,
		EventType:     "SettlementRunDisputed",
		PreviousState: previousState,
		NewState:      StatusDisputed,
		PartnerID:     sr.PartnerID,
		CurrencyCode:  sr.CurrencyCode,
		Timestamp:     sr.UpdatedAt,
	}, nil
}
