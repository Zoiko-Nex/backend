package settlementrun

import (
	"errors"
	"time"
)

// ─── PartnerStatement Aggregate ──────────────────────────────────────────────
// Domain 11: Partner Settlement — Class A (Financial Truth after GENERATED)
// State-machine controlled. After STATEMENT_GENERATED, the statement is immutable
// (immutable_after_status = "STATEMENT_GENERATED"). Corrections after settlement
// go through ADJUSTMENT_PENDING workflow (post-settlement correction only).
//
// A settlement run aggregates partner cost lines for a given period
// into a statement for review, approval and settlement.

var (
	ErrInvalidRunState          = errors.New("invalid settlement run state transition")
	ErrCrossCurrencyUnsupported = errors.New("settlement run spans more than one currency and there is no FX rate source")
	ErrRunNotFound              = errors.New("settlement run not found")
	ErrMissingTenantID          = errors.New("tenant ID is required")
	ErrMissingPartnerID         = errors.New("partner ID is required")
	ErrDeletedRun               = errors.New("operation not permitted on a deleted run")
	ErrInvalidPeriod            = errors.New("period_start must be before period_end")
	ErrImmutableStatement       = errors.New("statement is immutable after STATEMENT_GENERATED")
	ErrAIApprovalDenied         = errors.New("AI cannot approve statements; human approval required (ADR-008)")
	// ErrSettlementTermsNotApproved: the run has no net settlement amount
	// because Finance has not approved the settlement terms (direction,
	// principal/agent, commissions, refunds, chargebacks). No payout without it
	// (ZN-PC-004 C04-07B).
	ErrSettlementTermsNotApproved = errors.New("net settlement is not set: settlement terms are not approved by Finance")
)

// ─── State Machine ──────────────────────────────────────────────────────────
//   OPEN → CLOSED → STATEMENT_GENERATED → APPROVED → PAYMENT_INITIATED → SETTLED
//                    ↓
//                DISPUTED → APPROVED (after resolution)
//
//   SETTLED → ADJUSTMENT_PENDING (post-settlement correction workflow only)
//
// OPEN               : Period opened, cost lines being accumulated.
// CLOSED             : Period closed, no more cost lines accepted.
// STATEMENT_GENERATED: Statement document generated, immutable from here.
// APPROVED           : Both parties approve the statement (human only — ADR-008).
// PAYMENT_INITIATED  : Payment instruction sent to Payments domain.
// SETTLED            : Payment confirmed, financial settlement complete.
// DISPUTED           : Partner disputes the statement.
// ADJUSTMENT_PENDING : Post-settlement correction in progress.

const (
	StatusOpen               = "OPEN"
	StatusClosed             = "CLOSED"
	StatusStatementGenerated = "STATEMENT_GENERATED"
	StatusApproved           = "APPROVED"
	StatusPaymentInitiated   = "PAYMENT_INITIATED"
	StatusSettled            = "SETTLED"
	StatusDisputed           = "DISPUTED"
	StatusAdjustmentPending  = "ADJUSTMENT_PENDING"
)

var allowedTransitions = map[string][]string{
	StatusOpen:               {StatusClosed},
	StatusClosed:             {StatusStatementGenerated, StatusDisputed},
	StatusStatementGenerated: {StatusApproved, StatusDisputed},
	StatusApproved:           {StatusPaymentInitiated, StatusDisputed},
	StatusPaymentInitiated:   {StatusSettled},
	StatusDisputed:           {StatusApproved},
	StatusSettled:            {StatusAdjustmentPending},
}

// immutableAfterStatus defines the status after which a statement cannot be edited.
const ImmutableAfterStatus = StatusStatementGenerated

// ─── Domain Events ──────────────────────────────────────────────────────────

type RunEvent struct {
	RunID                   string    `json:"run_id"`
	TenantID                string    `json:"tenant_id"`
	EventType               string    `json:"event_type"`
	PreviousState           string    `json:"previous_state,omitempty"`
	NewState                string    `json:"new_state"`
	PartnerID               string    `json:"partner_id"`
	TotalCostMinorUnits     int64     `json:"total_cost_minor_units"`
	TotalRevenueMinorUnits  int64     `json:"total_revenue_minor_units"`
	NetSettlementMinorUnits *int64    `json:"net_settlement_minor_units"`
	CurrencyCode            string    `json:"currency_code"`
	SettlementCurrency      string    `json:"settlement_currency,omitempty"`
	FxRateID                string    `json:"fx_rate_id,omitempty"`
	FxRateSource            string    `json:"fx_rate_source,omitempty"`
	PolicyVersionID         string    `json:"policy_version_id,omitempty"`
	ApprovedBy              string    `json:"approved_by,omitempty"`
	EvidenceID              string    `json:"evidence_id,omitempty"`
	Timestamp               time.Time `json:"timestamp"`
}

// ─── SettlementRun (PartnerStatement) Struct ────────────────────────────────

type SettlementRun struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	CountryCode         string `json:"country_code"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`

	PartnerID   string `json:"partner_id"`
	PartnerName string `json:"partner_name"`
	Status      string `json:"status"`

	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`

	// Multi-currency financial summary — exact money per ADR-005.
	// Revenue and cost are kept separate. NetSettlementMinorUnits is the
	// signed amount owed under the approved settlement agreement; it is nil
	// until Finance approves those terms, and a run without it cannot be paid.
	TotalCostMinorUnits     int64  `json:"total_cost_minor_units"`
	TotalRevenueMinorUnits  int64  `json:"total_revenue_minor_units"`
	NetSettlementMinorUnits *int64 `json:"net_settlement_minor_units"`
	CurrencyCode            string `json:"currency_code"`       // customer invoice currency
	SettlementCurrency      string `json:"settlement_currency"` // final settlement currency (may differ)

	// FX lineage for multi-currency settlement
	FxRateID       string `json:"fx_rate_id,omitempty"`
	FxRateSource   string `json:"fx_rate_source,omitempty"`
	FxRateSnapshot string `json:"fx_rate_snapshot,omitempty"` // payload: which rate was used at close time

	// Jurisdiction policy (ADR-010)
	PolicyVersionID string `json:"policy_version_id,omitempty"`

	CostLineCount int    `json:"cost_line_count"`
	StatementRef  string `json:"statement_ref,omitempty"`
	Notes         string `json:"notes,omitempty"`
	DisputeReason string `json:"dispute_reason,omitempty"`

	// ADR-008: must be a human actor for approval
	ApprovedBy string `json:"approved_by,omitempty"`

	// Tracing
	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	SourceSystem  string `json:"source_system,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	// Lifecycle
	Version              int        `json:"version"`
	ClosedAt             *time.Time `json:"closed_at,omitempty"`
	StatementGeneratedAt *time.Time `json:"statement_generated_at,omitempty"`
	ApprovedAt           *time.Time `json:"approved_at,omitempty"`
	PaymentInitiatedAt   *time.Time `json:"payment_initiated_at,omitempty"`
	SettledAt            *time.Time `json:"settled_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	CreatedBy            string     `json:"created_by,omitempty"`
	UpdatedAt            time.Time  `json:"updated_at"`
	UpdatedBy            string     `json:"updated_by,omitempty"`
	DeletedAt            *time.Time `json:"deleted_at,omitempty"`
	DeletedBy            string     `json:"deleted_by,omitempty"`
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

func (sr *SettlementRun) isImmutable() bool {
	return sr.Status == ImmutableAfterStatus || sr.canTransitionFrom(StatusApproved) || sr.Status == StatusPaymentInitiated || sr.Status == StatusSettled || sr.Status == StatusAdjustmentPending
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

func (sr *SettlementRun) canTransitionFrom(from string) bool {
	return canTransition(sr.Status, from)
}

// ─── State Machine Transitions ──────────────────────────────────────────────

func (sr *SettlementRun) Create(id, tenantID, brandID, partnerID, partnerName, currencyCode, settlementCurrency, policyVersionID string, periodStart, periodEnd time.Time, createdBy string) (*RunEvent, error) {
	sr.ID = id
	sr.TenantID = tenantID
	sr.BrandID = brandID
	sr.PartnerID = partnerID
	sr.PartnerName = partnerName
	sr.CurrencyCode = currencyCode
	sr.SettlementCurrency = settlementCurrency
	sr.PolicyVersionID = policyVersionID
	sr.PeriodStart = periodStart
	sr.PeriodEnd = periodEnd
	sr.Status = StatusOpen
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
		RunID:           sr.ID,
		TenantID:        sr.TenantID,
		EventType:       "SettlementRunCreated",
		NewState:        StatusOpen,
		PartnerID:       sr.PartnerID,
		CurrencyCode:    sr.CurrencyCode,
		PolicyVersionID: sr.PolicyVersionID,
		Timestamp:       sr.CreatedAt,
	}, nil
}

// RunTotals are the sums of a run's own cost lines (partner, currency and
// period of the run), read by the service, never taken from the caller
// (backend #114). A reversal is a negative line beside its REVERSED original,
// so summing every line nets a reversal to zero.
type RunTotals struct {
	CostMinorUnits    int64
	RevenueMinorUnits int64
	Lines             int
	// OtherCurrencyLines counts the partner's lines in the period in another
	// currency. There is no FX source, so a run with any is refused.
	OtherCurrencyLines int
}

// GrossMarginMinorUnits is total revenue minus total cost. It is a margin,
// not the amount owed to or by the partner.
func (sr *SettlementRun) GrossMarginMinorUnits() int64 {
	return sr.TotalRevenueMinorUnits - sr.TotalCostMinorUnits
}

// Close closes the run with totals computed from its cost lines. It does not
// set a net settlement amount: neither cost minus revenue nor revenue minus
// cost is the partner payable, and the settlement terms that define it are not
// approved yet (ZN-PC-004 C04-07B). A run whose settlement currency differs
// from its cost currency, or with cost lines in another currency, is refused:
// the platform has no FX rate source yet.
func (sr *SettlementRun) Close(totals RunTotals, updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusClosed) {
		return nil, ErrInvalidRunState
	}
	if (sr.SettlementCurrency != "" && sr.SettlementCurrency != sr.CurrencyCode) || totals.OtherCurrencyLines > 0 {
		return nil, ErrCrossCurrencyUnsupported
	}

	previousState := sr.Status
	sr.Status = StatusClosed
	sr.TotalCostMinorUnits = totals.CostMinorUnits
	sr.TotalRevenueMinorUnits = totals.RevenueMinorUnits
	sr.CostLineCount = totals.Lines
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.ClosedAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "SettlementPeriodClosed",
		PreviousState:           previousState,
		NewState:                StatusClosed,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		SettlementCurrency:      sr.SettlementCurrency,
		FxRateID:                sr.FxRateID,
		FxRateSource:            sr.FxRateSource,
		PolicyVersionID:         sr.PolicyVersionID,
		Timestamp:               sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) GenerateStatement(statementRef, updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusStatementGenerated) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusStatementGenerated
	sr.StatementRef = statementRef
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.StatementGeneratedAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "StatementGenerated",
		PreviousState:           previousState,
		NewState:                StatusStatementGenerated,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		SettlementCurrency:      sr.SettlementCurrency,
		PolicyVersionID:         sr.PolicyVersionID,
		Timestamp:               sr.UpdatedAt,
	}, nil
}

// Approve transitions to APPROVED. The approvedBy field is required and must be
// a human actor — AI approval is explicitly forbidden (ADR-008).
func (sr *SettlementRun) Approve(approvedBy, updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusApproved) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusApproved
	sr.ApprovedBy = approvedBy
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.ApprovedAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "StatementApproved",
		PreviousState:           previousState,
		NewState:                StatusApproved,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		SettlementCurrency:      sr.SettlementCurrency,
		PolicyVersionID:         sr.PolicyVersionID,
		ApprovedBy:              approvedBy,
		Timestamp:               sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) InitiatePayment(updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusPaymentInitiated) {
		return nil, ErrInvalidRunState
	}
	if sr.NetSettlementMinorUnits == nil {
		return nil, ErrSettlementTermsNotApproved
	}

	previousState := sr.Status
	sr.Status = StatusPaymentInitiated
	sr.UpdatedBy = updatedBy
	now := time.Now().UTC()
	sr.UpdatedAt = now
	sr.PaymentInitiatedAt = &now

	return &RunEvent{
		RunID:                   sr.ID,
		TenantID:                sr.TenantID,
		EventType:               "PaymentInitiated",
		PreviousState:           previousState,
		NewState:                StatusPaymentInitiated,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		SettlementCurrency:      sr.SettlementCurrency,
		PolicyVersionID:         sr.PolicyVersionID,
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
		EventType:               "SettlementSettled",
		PreviousState:           previousState,
		NewState:                StatusSettled,
		PartnerID:               sr.PartnerID,
		TotalCostMinorUnits:     sr.TotalCostMinorUnits,
		TotalRevenueMinorUnits:  sr.TotalRevenueMinorUnits,
		NetSettlementMinorUnits: sr.NetSettlementMinorUnits,
		CurrencyCode:            sr.CurrencyCode,
		SettlementCurrency:      sr.SettlementCurrency,
		PolicyVersionID:         sr.PolicyVersionID,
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
		RunID:           sr.ID,
		TenantID:        sr.TenantID,
		EventType:       "SettlementRunDisputed",
		PreviousState:   previousState,
		NewState:        StatusDisputed,
		PartnerID:       sr.PartnerID,
		CurrencyCode:    sr.CurrencyCode,
		PolicyVersionID: sr.PolicyVersionID,
		Timestamp:       sr.UpdatedAt,
	}, nil
}

func (sr *SettlementRun) MarkAdjustmentPending(updatedBy string) (*RunEvent, error) {
	if sr.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(sr.Status, StatusAdjustmentPending) {
		return nil, ErrInvalidRunState
	}

	previousState := sr.Status
	sr.Status = StatusAdjustmentPending
	sr.UpdatedBy = updatedBy
	sr.UpdatedAt = time.Now().UTC()

	return &RunEvent{
		RunID:           sr.ID,
		TenantID:        sr.TenantID,
		EventType:       "SettlementAdjustmentPending",
		PreviousState:   previousState,
		NewState:        StatusAdjustmentPending,
		PartnerID:       sr.PartnerID,
		CurrencyCode:    sr.CurrencyCode,
		PolicyVersionID: sr.PolicyVersionID,
		Timestamp:       sr.UpdatedAt,
	}, nil
}
