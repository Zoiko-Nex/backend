package recurring

import "time"

// Changes to a line, as ordering names them. A SIM change does not touch the plan.
const (
	LineSuspend    = "SUSPEND"
	LineResume     = "RESUME"
	LineChangePlan = "CHANGE_PLAN"
	LineTurnOff    = "TURN_OFF"
)

// LineAction is a change the carrier has made to a line.
type LineAction struct {
	ID             string    `json:"line_action_id"`
	TenantID       string    `json:"tenant_id"`
	BrandID        string    `json:"brand_id"`
	SubscriptionID string    `json:"subscription_id"`
	Kind           string    `json:"kind"`
	Reason         string    `json:"reason"`
	ProductID      string    `json:"product_id"`
	PriceRuleID    string    `json:"price_rule_id"`
	Actor          string    `json:"requested_by"`
	FinishedAt     time.Time `json:"finished_at"`
	EvidenceID     string    `json:"evidence_id"`
	CorrelationID  string    `json:"correlation_id"`
}

// NewPlan is what a line would pay after a plan change, before tax.
type NewPlan struct {
	ProductID         string   `json:"product_id"`
	PriceRuleID       string   `json:"price_rule_id"`
	PlanName          string   `json:"plan_name"`
	MonthlyMinorUnits int64    `json:"monthly_minor_units"`
	CurrencyCode      string   `json:"currency_code"`
	From              string   `json:"from"`
	OffersThatEnd     []string `json:"offers_that_end"`
}
