package dto

import "time"

// ReconciliationRunResponse redlines internal tracing and platform identifiers.
type ReconciliationRunResponse struct {
	ID                string     `json:"id"`
	RunType           string     `json:"run_type"`
	Status            string     `json:"status"`
	PeriodStart       time.Time  `json:"period_start"`
	PeriodEnd         time.Time  `json:"period_end"`
	RecordsChecked    int64      `json:"records_checked"`
	RecordsMatched    int64      `json:"records_matched"`
	RecordsMismatched int64      `json:"records_mismatched"`
	RecordsMissing    int64      `json:"records_missing"`
	LeakageCases      int        `json:"leakage_cases_opened"`
	StartedAt         time.Time  `json:"started_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
}

// LeakageCaseResponse redlines internal investigation audit trails.
type LeakageCaseResponse struct {
	ID                      string     `json:"id"`
	RunID                   string     `json:"run_id"`
	LeakageType             string     `json:"leakage_type"`
	Severity                string     `json:"severity"`
	Status                  string     `json:"status"`
	SourceAggregateType     string     `json:"source_aggregate_type,omitempty"`
	SourceAggregateID       string     `json:"source_aggregate_id,omitempty"`
	Description             string     `json:"description"`
	LeakageAmountMinorUnits *int64     `json:"leakage_amount_minor_units,omitempty"`
	CurrencyCode            string     `json:"currency_code,omitempty"`
	ResolutionNotes         string     `json:"resolution_notes,omitempty"`
	AssignedTo              string     `json:"assigned_to,omitempty"`
	DetectedAt              time.Time  `json:"detected_at"`
	ResolvedAt              *time.Time `json:"resolved_at,omitempty"`
}

// AssuranceRuleResponse redlines internal configuration orchestration.
type AssuranceRuleResponse struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Description       string    `json:"description,omitempty"`
	RuleType          string    `json:"rule_type"`
	Status            string    `json:"status"`
	ConfigJSON        string    `json:"config_json"`
	ApplicableRunType string    `json:"applicable_run_type"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}
