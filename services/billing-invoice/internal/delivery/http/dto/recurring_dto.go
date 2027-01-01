package dto

import (
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/recurring"
)

// SubscriptionResponse is a line's running plan.
type SubscriptionResponse struct {
	ID               string                `json:"subscription_id"`
	BrandID          string                `json:"brand_id"`
	AccountID        string                `json:"account_id"`
	CustomerID       string                `json:"customer_id"`
	LineReference    string                `json:"line_reference"`
	ProductID        string                `json:"product_id"`
	PriceRuleID      string                `json:"price_rule_id"`
	PlanName         string                `json:"plan_name"`
	AmountMinorUnits int64                 `json:"amount_minor_units"`
	CurrencyCode     string                `json:"currency_code"`
	Status           string                `json:"status"`
	StatusReason     string                `json:"status_reason,omitempty"`
	StartedOn        string                `json:"started_on"`
	NextBillOn       string                `json:"next_bill_on"`
	CancelledAt      *time.Time            `json:"cancelled_at,omitempty"`
	Internal         bool                  `json:"internal"`
	BillingHold      bool                  `json:"billing_hold"`
	HoldReason       string                `json:"hold_reason,omitempty"`
	Offers           []recurring.Enrolment `json:"offers,omitempty"`
}

// PromotionRequest is a new version of an offer.
type PromotionRequest struct {
	BrandID        string    `json:"brand_id"`
	Code           string    `json:"code"`
	Name           string    `json:"name"`
	PercentBps     int       `json:"percent_bps"`
	MaxPaidCycles  int       `json:"max_paid_cycles"`
	ProductIDs     []string  `json:"product_ids"`
	Combinable     bool      `json:"combinable"`
	EnrolFrom      time.Time `json:"enrol_from"`
	EnrolUntil     time.Time `json:"enrol_until"`
	TermsReference string    `json:"terms_reference"`
}
