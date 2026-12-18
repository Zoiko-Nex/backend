package dto

import "time"

// ─── Fraud Case DTOs ────────────────────────────────────────────────────────

type FraudCaseResponse struct {
	ID               string  `json:"id"`
	CountryCode      string  `json:"country_code"`
	JurisdictionCode string  `json:"jurisdiction_code"`
	CaseType         string  `json:"case_type"`
	Status           string  `json:"status"`
	RiskLevel        string  `json:"risk_level"`
	Priority         string  `json:"priority"`
	Description      *string `json:"description,omitempty"`
	AssignedTo       *string `json:"assigned_to,omitempty"`
	ResolutionNotes  *string `json:"resolution_notes,omitempty"`
	ReportChannel    string  `json:"report_channel,omitempty"`
	FraudConfirmed   *bool   `json:"fraud_confirmed,omitempty"`

	// Subject References
	CustomerID   *string `json:"customer_id,omitempty"`
	SubscriberID *string `json:"subscriber_id,omitempty"`
	AccountID    *string `json:"account_id,omitempty"`

	// Lifecycle
	Version    int        `json:"version"`
	DetectedAt time.Time  `json:"detected_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`

	// Note: Internal Scores, AI logic, and Class A IDs (Correlation, etc.)
	// are physically redlined from this public DTO.
}

type FraudDashboardResponse struct {
	StatusCounts map[string]int `json:"status_counts"`
}

// ─── Risk Signal DTOs ───────────────────────────────────────────────────────

type RiskSignalResponse struct {
	ID           string    `json:"id"`
	SignalSource string    `json:"signal_source"`
	SignalType   string    `json:"signal_type"`
	DetectedAt   time.Time `json:"detected_at"`

	// SCORED, or UNSCORED when the AI scorer failed or is not configured.
	ScoringStatus        string `json:"scoring_status"`
	ScoringFailureReason string `json:"scoring_failure_reason,omitempty"`

	// AI telemetry (Conditional - hidden by default unless scoped)
	ModelConfidence *float64 `json:"model_confidence,omitempty"`

	// Note: SignalScore and RawSignal are redlined (Class A internal).
}

// ─── Fraud Rule DTOs ────────────────────────────────────────────────────────

type FraudRuleResponse struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description *string   `json:"description,omitempty"`
	RuleType    string    `json:"rule_type"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	// Note: ConfigJSON is redlined. Clients see the rule's active status
	// and name, but not the specific thresholds or detection logic.
}
