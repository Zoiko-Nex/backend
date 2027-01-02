package recurring

import (
	"fmt"
	"strings"
	"time"
)

// HoldInternal is why an internal line's bills are held from the start.
const HoldInternal = "a line of the company group: no bill until its billing is approved"

// NoFeeOnHold: the plan's bills are held.
const NoFeeOnHold = "BILLING_ON_HOLD"

// InternalLine is ordering's word on whether a line is the group's own.
type InternalLine struct {
	TenantID, BrandID, LineReference, Actor, CorrelationID string
	Internal                                               bool
	ChangedAt                                              time.Time
}

// Hold stops bills from being made for the plan. The plan itself runs on.
func (s *Subscription) Hold(reason, actor string) error {
	switch {
	case s.Status == SubCancelled:
		return fmt.Errorf("%w: the plan is cancelled", ErrConflict)
	case s.BillingHold:
		return fmt.Errorf("%w: the plan's bills are held already", ErrConflict)
	case strings.TrimSpace(reason) == "":
		return Invalid("reason is required")
	}
	s.BillingHold, s.HoldReason, s.UpdatedBy = true, reason, actor
	return nil
}

// Release lets bills be made from first on, the 1st of a month. elsewhere is
// the last day another system billed the line for, nil when none ever did: no
// day is billed by both.
func (s *Subscription) Release(reason, actor string, first time.Time, elsewhere *time.Time) error {
	switch {
	case s.Status == SubCancelled:
		return fmt.Errorf("%w: the plan is cancelled", ErrConflict)
	case !s.BillingHold:
		return fmt.Errorf("%w: the plan's bills are not held", ErrConflict)
	case strings.TrimSpace(reason) == "":
		return Invalid("reason is required")
	case elsewhere != nil && !first.After(*elsewhere):
		return Invalid("the line was billed elsewhere up to %s: the first bill here must be for a later month", elsewhere.Format(time.DateOnly))
	}
	s.BillingHold, s.HoldReason, s.NextBillOn, s.BilledElsewhereTo, s.UpdatedBy = false, reason, first, elsewhere, actor
	return nil
}

// TrialLine is what one held plan would be billed for a month, before tax.
type TrialLine struct {
	SubscriptionID    string          `json:"subscription_id"`
	AccountID         string          `json:"account_id"`
	CustomerID        string          `json:"customer_id"`
	LineReference     string          `json:"line_reference"`
	Internal          bool            `json:"internal"`
	HoldReason        string          `json:"hold_reason"`
	PlanName          string          `json:"plan_name"`
	CurrencyCode      string          `json:"currency_code"`
	MonthlyMinorUnits int64           `json:"monthly_minor_units"`
	Discounts         []TrialDiscount `json:"discounts"`
	NetMinorUnits     int64           `json:"net_minor_units"`
}

type TrialDiscount struct {
	Name             string `json:"name"`
	AmountMinorUnits int64  `json:"amount_minor_units"`
}

// TrialTotal sums a currency.
type TrialTotal struct {
	CurrencyCode  string `json:"currency_code"`
	Lines         int    `json:"lines"`
	NetMinorUnits int64  `json:"net_minor_units"`
}

// TrialBills are never stored, sent or posted.
type TrialBills struct {
	Month       string       `json:"month"`
	TaxIncluded bool         `json:"tax_included"` // always false
	Lines       []TrialLine  `json:"lines"`
	Totals      []TrialTotal `json:"totals"`
}
