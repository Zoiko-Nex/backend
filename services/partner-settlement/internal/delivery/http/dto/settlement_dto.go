package dto

import "time"

// CostLineResponse redlines internal tracing and platform identifiers.
type CostLineResponse struct {
	ID                      string  `json:"id"`
	PartnerID               string  `json:"partner_id"`
	PartnerName             string  `json:"partner_name"`
	SettlementType          string  `json:"settlement_type"`
	Status                  string  `json:"status"`
	CostAmountMinorUnits    int64   `json:"cost_amount_minor_units"`
	RevenueAmountMinorUnits *int64  `json:"revenue_amount_minor_units,omitempty"`
	SharePercentage         *string `json:"share_percentage,omitempty"`
	CurrencyCode            string  `json:"currency_code"`
	SettlementPeriod        string  `json:"settlement_period,omitempty"`
	RecordedAt              time.Time `json:"recorded_at"`
}

// SettlementRunResponse redlines settlement orchestration telemetry.
type SettlementRunResponse struct {
	ID                      string    `json:"id"`
	PartnerID               string    `json:"partner_id"`
	PartnerName             string    `json:"partner_name"`
	Status                  string    `json:"status"`
	PeriodStart             time.Time `json:"period_start"`
	PeriodEnd               time.Time `json:"period_end"`
	TotalCostMinorUnits     int64     `json:"total_cost_minor_units"`
	TotalRevenueMinorUnits  int64     `json:"total_revenue_minor_units"`
	GrossMarginMinorUnits   int64     `json:"gross_margin_minor_units"`
	NetSettlementMinorUnits *int64    `json:"net_settlement_minor_units"` // null until Finance approves the settlement terms
	CurrencyCode            string    `json:"currency_code"`
	SettlementCurrency      string    `json:"settlement_currency"`
	CostLineCount           int       `json:"cost_line_count"`
	StatementRef            string    `json:"statement_ref,omitempty"`
	CreatedAt               time.Time `json:"created_at"`
}

// DisputeResponse redlines internal investigation audit trails.
type DisputeResponse struct {
	ID                         string     `json:"id"`
	RunID                      string     `json:"run_id"`
	PartnerID                  string     `json:"partner_id"`
	Status                     string     `json:"status"`
	Reason                     string     `json:"reason"`
	ResolutionNotes            string     `json:"resolution_notes,omitempty"`
	AdjustmentAmountMinorUnits *int64     `json:"adjustment_amount_minor_units,omitempty"`
	CurrencyCode               string     `json:"currency_code,omitempty"`
	OpenedAt                   time.Time  `json:"opened_at"`
	ResolvedAt                 *time.Time `json:"resolved_at,omitempty"`
}
