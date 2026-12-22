package reconciliation

import (
	"errors"
	"time"
)

// ─── Reconciliation Run Aggregate ───────────────────────────────────────────
// Domain 14: Revenue Assurance — Class B (Operational Truth)
// State-machine controlled. Soft delete only.
//
// Revenue Assurance is read-only against all other domains.
// It owns only its reconciliation run results and leakage cases.
// It MUST NOT write to any other domain's tables (P1-9, ZN-ADR-009).
//
// Reconciliation traces the money chain:
//   Product Rule → Usage → Rating → Tax → Invoice → Payment → Settlement → Ledger → Evidence

// ─── Domain Errors ──────────────────────────────────────────────────────────

var (
	ErrInvalidRunState    = errors.New("invalid reconciliation run state transition")
	ErrRunNotFound        = errors.New("reconciliation run not found")
	ErrInvalidRunType     = errors.New("invalid reconciliation run type")
	ErrMissingTenantID    = errors.New("tenant ID is required")
	ErrMissingRunType     = errors.New("run type is required")
	ErrInvalidPeriod      = errors.New("period_start must be before period_end")
	ErrDeletedRun         = errors.New("operation not permitted on a deleted run")
	ErrRunAlreadyTerminal = errors.New("run is already in a terminal state")
)

// ─── Run Type Constants ─────────────────────────────────────────────────────
// Each run type reconciles a specific pair of adjacent domains
// in the money trace chain.

const (
	RunTypeUsageToRating       = "USAGE_TO_RATING"
	RunTypeRatingToBilling     = "RATING_TO_BILLING"
	RunTypeBillingToPayment    = "BILLING_TO_PAYMENT"
	RunTypePaymentToSettlement = "PAYMENT_TO_SETTLEMENT"
	RunTypeFullChain           = "FULL_CHAIN"
	// RunTypeCarrierToBilling compares the lines ZoikoNex bills with what the
	// carrier reports for each (MVNO-C business flows section 6). Check only.
	RunTypeCarrierToBilling = "CARRIER_TO_BILLING"
)

// ValidRunTypes is the set of allowed run type values.
var ValidRunTypes = map[string]bool{
	RunTypeUsageToRating:       true,
	RunTypeRatingToBilling:     true,
	RunTypeBillingToPayment:    true,
	RunTypePaymentToSettlement: true,
	RunTypeFullChain:           true,
	RunTypeCarrierToBilling:    true,
}

// ─── State Machine Constants ────────────────────────────────────────────────
// Reconciliation run lifecycle:
//   RUNNING → COMPLETED / FAILED / PARTIAL
//
// RUNNING   : Run is actively processing records.
// COMPLETED : All segments finished successfully.
// FAILED    : Run encountered a fatal error and did not produce results.
// PARTIAL   : Some segments completed but others failed.
//
// All terminal states are final — no transitions out.

const (
	StatusRunning   = "RUNNING"
	StatusCompleted = "COMPLETED"
	StatusFailed    = "FAILED"
	StatusPartial   = "PARTIAL"
)

// allowedTransitions defines the legal state machine transitions.
var allowedTransitions = map[string][]string{
	StatusRunning: {StatusCompleted, StatusFailed, StatusPartial},
	// COMPLETED, FAILED, PARTIAL are terminal — no transitions out.
}

// ─── Domain Events ──────────────────────────────────────────────────────────

// RunEvent represents a domain event produced by reconciliation run state transitions.
type RunEvent struct {
	RunID              string    `json:"run_id"`
	TenantID           string    `json:"tenant_id"`
	EventType          string    `json:"event_type"`
	PreviousState      string    `json:"previous_state,omitempty"`
	NewState           string    `json:"new_state"`
	RunType            string    `json:"run_type"`
	RecordsChecked     int64     `json:"records_checked"`
	RecordsMismatched  int64     `json:"records_mismatched"`
	RecordsMissing     int64     `json:"records_missing"`
	LeakageCasesOpened int       `json:"leakage_cases_opened"`
	Timestamp          time.Time `json:"timestamp"`
}

// ─── ReconciliationRun Struct ───────────────────────────────────────────────

// ReconciliationRun represents a single reconciliation execution that checks
// completeness and accuracy between two adjacent domains in the money chain.
type ReconciliationRun struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	CountryCode         string `json:"country_code"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`

	RunType     string    `json:"run_type"`
	Status      string    `json:"status"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`

	// Result counts
	RecordsChecked    int64 `json:"records_checked"`
	RecordsMatched    int64 `json:"records_matched"`
	RecordsMismatched int64 `json:"records_mismatched"`
	RecordsMissing    int64 `json:"records_missing"`

	LeakageCasesOpened int    `json:"leakage_cases_opened"`
	SummaryNotes       string `json:"summary_notes,omitempty"`
	ErrorDetails       string `json:"error_details,omitempty"`

	// Tracing (mandatory schema baseline — Appendix A)
	CorrelationID string `json:"correlation_id,omitempty"`
	CausationID   string `json:"causation_id,omitempty"`
	SourceSystem  string `json:"source_system,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	// Lifecycle
	Version     int        `json:"version"`
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	CreatedBy   string     `json:"created_by,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
	UpdatedBy   string     `json:"updated_by,omitempty"`
	DeletedAt   *time.Time `json:"deleted_at,omitempty"` // Soft delete only (Class B)
	DeletedBy   string     `json:"deleted_by,omitempty"`
}

// ─── Validation ─────────────────────────────────────────────────────────────

// Validate checks structural invariants of a ReconciliationRun.
func (r *ReconciliationRun) Validate() error {
	if r.TenantID == "" {
		return ErrMissingTenantID
	}
	if r.RunType == "" {
		return ErrMissingRunType
	}
	if !ValidRunTypes[r.RunType] {
		return ErrInvalidRunType
	}
	if !r.PeriodEnd.IsZero() && !r.PeriodStart.IsZero() && r.PeriodStart.After(r.PeriodEnd) {
		return ErrInvalidPeriod
	}
	return nil
}

// canTransition checks whether a state transition is legal.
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

// Start initialises a new reconciliation run in the RUNNING state.
func (r *ReconciliationRun) Start(id, tenantID, brandID, runType string, periodStart, periodEnd time.Time, createdBy string) (*RunEvent, error) {
	r.ID = id
	r.TenantID = tenantID
	r.BrandID = brandID
	r.RunType = runType
	r.PeriodStart = periodStart
	r.PeriodEnd = periodEnd
	r.Status = StatusRunning
	r.Version = 1
	now := time.Now().UTC()
	r.StartedAt = now
	r.CreatedAt = now
	r.CreatedBy = createdBy
	r.UpdatedAt = now
	r.UpdatedBy = createdBy
	r.DataResidencyRegion = "us-east-1"

	if err := r.Validate(); err != nil {
		return nil, err
	}

	return &RunEvent{
		RunID:     r.ID,
		TenantID:  r.TenantID,
		EventType: "RunStarted",
		NewState:  StatusRunning,
		RunType:   r.RunType,
		Timestamp: r.CreatedAt,
	}, nil
}

// Complete transitions the run to COMPLETED with result counts.
func (r *ReconciliationRun) Complete(checked, matched, mismatched, missing int64, leakageCases int, summaryNotes, evidenceID, updatedBy string) (*RunEvent, error) {
	if err := validCounts(checked, matched, mismatched, missing, leakageCases); err != nil {
		return nil, err
	}
	if r.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(r.Status, StatusCompleted) {
		return nil, ErrInvalidRunState
	}

	previousState := r.Status
	r.Status = StatusCompleted
	r.RecordsChecked = checked
	r.RecordsMatched = matched
	r.RecordsMismatched = mismatched
	r.RecordsMissing = missing
	r.LeakageCasesOpened = leakageCases
	r.SummaryNotes = summaryNotes
	if evidenceID != "" {
		r.EvidenceID = evidenceID
	}
	r.UpdatedBy = updatedBy
	now := time.Now().UTC()
	r.UpdatedAt = now
	r.CompletedAt = &now

	return &RunEvent{
		RunID:              r.ID,
		TenantID:           r.TenantID,
		EventType:          "RunCompleted",
		PreviousState:      previousState,
		NewState:           StatusCompleted,
		RunType:            r.RunType,
		RecordsChecked:     r.RecordsChecked,
		RecordsMismatched:  r.RecordsMismatched,
		RecordsMissing:     r.RecordsMissing,
		LeakageCasesOpened: r.LeakageCasesOpened,
		Timestamp:          r.UpdatedAt,
	}, nil
}

// Fail transitions the run to FAILED.
func (r *ReconciliationRun) Fail(errorDetails, updatedBy string) (*RunEvent, error) {
	if r.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(r.Status, StatusFailed) {
		return nil, ErrInvalidRunState
	}

	previousState := r.Status
	r.Status = StatusFailed
	r.ErrorDetails = errorDetails
	r.UpdatedBy = updatedBy
	now := time.Now().UTC()
	r.UpdatedAt = now
	r.CompletedAt = &now

	return &RunEvent{
		RunID:         r.ID,
		TenantID:      r.TenantID,
		EventType:     "RunFailed",
		PreviousState: previousState,
		NewState:      StatusFailed,
		RunType:       r.RunType,
		Timestamp:     r.UpdatedAt,
	}, nil
}

// Partial transitions the run to PARTIAL (some segments failed).
func (r *ReconciliationRun) Partial(checked, matched, mismatched, missing int64, leakageCases int, summaryNotes, errorDetails, evidenceID, updatedBy string) (*RunEvent, error) {
	if err := validCounts(checked, matched, mismatched, missing, leakageCases); err != nil {
		return nil, err
	}
	if r.DeletedAt != nil {
		return nil, ErrDeletedRun
	}
	if !canTransition(r.Status, StatusPartial) {
		return nil, ErrInvalidRunState
	}

	previousState := r.Status
	r.Status = StatusPartial
	r.RecordsChecked = checked
	r.RecordsMatched = matched
	r.RecordsMismatched = mismatched
	r.RecordsMissing = missing
	r.LeakageCasesOpened = leakageCases
	r.SummaryNotes = summaryNotes
	r.ErrorDetails = errorDetails
	if evidenceID != "" {
		r.EvidenceID = evidenceID
	}
	r.UpdatedBy = updatedBy
	now := time.Now().UTC()
	r.UpdatedAt = now
	r.CompletedAt = &now

	return &RunEvent{
		RunID:              r.ID,
		TenantID:           r.TenantID,
		EventType:          "RunPartial",
		PreviousState:      previousState,
		NewState:           StatusPartial,
		RunType:            r.RunType,
		RecordsChecked:     r.RecordsChecked,
		RecordsMismatched:  r.RecordsMismatched,
		RecordsMissing:     r.RecordsMissing,
		LeakageCasesOpened: r.LeakageCasesOpened,
		Timestamp:          r.UpdatedAt,
	}, nil
}

// ErrNegativeCount is returned when a run result carries a negative count.
var ErrNegativeCount = errors.New("reconciliation counts must not be negative")

// validCounts refuses a run result with a negative count (backend #114).
func validCounts(checked, matched, mismatched, missing int64, leakageCases int) error {
	if checked < 0 || matched < 0 || mismatched < 0 || missing < 0 || leakageCases < 0 {
		return ErrNegativeCount
	}
	return nil
}
