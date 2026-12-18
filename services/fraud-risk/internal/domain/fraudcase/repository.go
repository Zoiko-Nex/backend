package fraudcase

import (
	"context"
	"time"
)

// ─── Fraud Case Aggregate ────────────────────────────────────────────────────
// Domain 16: Fraud & Risk — Class B (Operational Truth)
// State-machine controlled. Soft delete only.
// Material changes generate events and evidence.

// FraudCase is the primary aggregate for tracking fraud investigations.
// AI may score and recommend actions, but only governed workflows enact them.
type FraudCase struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenant_id"`
	BrandID             string `json:"brand_id"`
	CountryCode         string `json:"country_code"`
	JurisdictionCode    string `json:"jurisdiction_code"`
	DataResidencyRegion string `json:"data_residency_region"`

	// Subject references (external IDs — fraud-risk does not own these)
	CustomerID   string `json:"customer_id,omitempty"`
	SubscriberID string `json:"subscriber_id,omitempty"`
	AccountID    string `json:"account_id,omitempty"`

	// Case classification
	CaseType          string `json:"case_type"`
	Status            string `json:"status"`
	RiskScore         int    `json:"risk_score"`
	RiskLevel         string `json:"risk_level"`
	Priority          string `json:"priority"`
	Description       string `json:"description,omitempty"`
	EvidenceSummary   string `json:"evidence_summary,omitempty"`   // JSONB stored as string
	RecommendedAction string `json:"recommended_action,omitempty"` // AI recommendation ONLY — not a direct action
	AssignedTo        string `json:"assigned_to,omitempty"`
	ResolutionNotes   string `json:"resolution_notes,omitempty"`
	// ReportChannel is how the case came in; CUSTOMER_REPORT counts as a
	// customer complaint. Required for SIM_SWAP_FRAUD.
	ReportChannel string `json:"report_channel,omitempty"`
	// FraudConfirmed is the investigator's finding: nil until decided.
	// Required when a SIM_SWAP_FRAUD case is resolved.
	FraudConfirmed *bool `json:"fraud_confirmed,omitempty"`

	// Tracing & evidence (mandatory schema baseline)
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

// RiskSignal represents a fraud detection signal linked to a case.
// Append-mostly (Class B) — signals are created, not updated.
type RiskSignal struct {
	ID                  string `json:"id"`
	FraudCaseID         string `json:"fraud_case_id,omitempty"`
	TenantID            string `json:"tenant_id"`
	DataResidencyRegion string `json:"data_residency_region"`

	SignalSource string `json:"signal_source"`
	SignalType   string `json:"signal_type"`
	SignalScore  int    `json:"signal_score"`

	// AI guardrail fields — every AI-generated signal MUST record these
	ModelID          string  `json:"model_id,omitempty"`
	ModelVersion     string  `json:"model_version,omitempty"`
	ModelConfidence  float64 `json:"model_confidence,omitempty"`
	ModelExplanation string  `json:"model_explanation,omitempty"`

	RawSignal     string `json:"raw_signal"` // JSONB stored as string
	CorrelationID string `json:"correlation_id,omitempty"`
	EvidenceID    string `json:"evidence_id,omitempty"`

	DetectedAt time.Time `json:"detected_at"`
}

// Outbox represents a transactional outbox record.
// Written in the same DB transaction as the state change to guarantee
// zero event loss even during broker failures (P0-4).
type Outbox struct {
	ID            string    `json:"id"`
	AggregateType string    `json:"aggregate_type"`
	AggregateID   string    `json:"aggregate_id"`
	EventType     string    `json:"event_type"`
	PayloadJSON   string    `json:"payload_json"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"`
}

// ─── Repository Interfaces ──────────────────────────────────────────────────

// FraudCaseRepository defines persistence operations for FraudCase aggregates.
type FraudCaseRepository interface {
	Create(ctx context.Context, fc *FraudCase) error
	GetByID(ctx context.Context, tenantID, id string) (*FraudCase, error)
	Update(ctx context.Context, fc *FraudCase) error
	ListByTenant(ctx context.Context, tenantID, status, caseType, riskLevel string, limit int, cursor string) ([]FraudCase, string, error)
	ListByCustomer(ctx context.Context, tenantID, customerID string, limit int) ([]FraudCase, error)
	CountByStatus(ctx context.Context, tenantID string) (map[string]int, error)
	// SIMSwapMetrics summarises SIM_SWAP_FRAUD cases detected in [from, to).
	SIMSwapMetrics(ctx context.Context, tenantID string, from, to time.Time) (*SIMSwapMetrics, error)
	// FindOpenCaseForSubject returns the id of the newest case that is still
	// being worked (OPEN, INVESTIGATING or ESCALATED) about the same
	// subscriber, account or customer, in that order of preference. It returns
	// "" when there is none. Empty subject fields are ignored.
	FindOpenCaseForSubject(ctx context.Context, tenantID string, subject CaseSubject) (string, error)
}

// CaseSubject identifies who a risk signal is about. Values are UUIDs.
type CaseSubject struct {
	SubscriberID string
	AccountID    string
	CustomerID   string
}

// Empty reports whether the subject names no one.
func (s CaseSubject) Empty() bool {
	return s.SubscriberID == "" && s.AccountID == "" && s.CustomerID == ""
}

// RiskSignalRepository defines persistence operations for RiskSignal records.
type RiskSignalRepository interface {
	Create(ctx context.Context, signal *RiskSignal) error
	ListByCaseID(ctx context.Context, caseID string, limit int) ([]RiskSignal, error)
	ListByTenant(ctx context.Context, tenantID string, limit int, cursor string) ([]RiskSignal, string, error)
	CountByCaseID(ctx context.Context, caseID string) (int, error)
}

// OutboxRepository defines persistence operations for the transactional outbox.
type OutboxRepository interface {
	Create(ctx context.Context, msg *Outbox) error
	GetPending(ctx context.Context, limit int) ([]Outbox, error)
	MarkProcessed(ctx context.Context, id string) error
	// MarkFailed records a publish failure and parks the message once it has
	// exhausted maxRetries. Without it a message that can never publish stays
	// PENDING and is retried on every poll for as long as the service runs.
	MarkFailed(ctx context.Context, id, lastError string, maxRetries int) error
}

// SIMSwapMetrics are the fraud figures of the FCC SIM-change record
// (47 CFR 64.2010(h)(8)) for one period, from SIM_SWAP_FRAUD cases detected in
// it. CaseIDs lists every case counted, so a report can show its sources.
type SIMSwapMetrics struct {
	CasesOpened int `json:"cases_opened"`
	// Complaints are cases opened from a customer report.
	Complaints int `json:"complaints"`
	// ConfirmedFraudulent are cases the investigator confirmed as fraud.
	ConfirmedFraudulent int `json:"confirmed_fraudulent"`
	// Undecided are cases with no finding yet.
	Undecided int `json:"undecided"`
	// MeanRemediationSeconds is the mean time from detection to resolution of
	// the confirmed cases that are resolved; nil when there are none.
	MeanRemediationSeconds *int64   `json:"mean_remediation_seconds"`
	CaseIDs                []string `json:"case_ids"`
}
