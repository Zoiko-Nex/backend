// Package recurring holds the rules of monthly billing: a line's running plan
// (Subscription), the discount offers on it (Promotion), and the monthly bill
// run (backend #227, #224).
package recurring

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/money"
)

var (
	ErrNotFound = errors.New("not found")
	ErrInvalid  = errors.New("invalid request")
	ErrConflict = errors.New("conflict with the current state")
	// ErrEmailUnavailable: customer-account is not set or did not answer.
	ErrEmailUnavailable = errors.New("the email service cannot be asked now")
	ErrNoBillDetails    = errors.New("the brand has no bill details: add who its bills come from first")
	ErrVersionConflict  = errors.New("changed by someone else at the same time; read it again")
	ErrAlreadyBilled    = errors.New("this plan is already billed for the month")
	ErrNotEligible      = errors.New("the plan is not eligible for this offer")
	ErrPriceUnusable    = errors.New("the catalogue price cannot be billed monthly")
	ErrCatalogue        = errors.New("could not read the product catalogue")
	ErrNotConfigured    = errors.New("monthly billing is not set up on this server: its tax service account or the evidence ledger is missing")
	ErrNotEnabled       = errors.New("monthly billing is not switched on for this brand")
	ErrRunNotReady      = errors.New("the bill run is not ready to issue")
	ErrIdentityRequired = errors.New("an authenticated person is required")
	ErrSelfApproval     = errors.New("the person who asked for this cannot approve it")
)

// Invalid wraps ErrInvalid with what is wrong.
func Invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Subscription states.
const (
	SubActive    = "ACTIVE"
	SubSuspended = "SUSPENDED"
	SubCancelled = "CANCELLED"
)

// Price is what the catalogue says a plan costs.
type Price struct {
	ProductID        string
	PriceRuleID      string
	PlanName         string
	AmountMinorUnits int64
	CurrencyCode     string
	TaxCategory      string
}

// Subscription is one line's running plan.
type Subscription struct {
	ID                  string
	TenantID            string
	BrandID             string
	DataResidencyRegion string
	JurisdictionCode    string
	AccountID           string
	CustomerID          string
	LineReference       string
	Price
	Status        string
	StatusReason  string
	StartedOn     time.Time
	NextBillOn    time.Time
	CancelledAt   *time.Time
	Version       int
	CorrelationID string
	CreatedBy     string
	UpdatedBy     string
	// Internal: a line the company group uses itself.
	Internal bool
	// BillingHold: the plan runs, but no bill is made from it.
	BillingHold       bool
	HoldReason        string
	BilledElsewhereTo *time.Time
}

// FirstOfMonth is the 1st of t's month, as a date (UTC midnight).
func FirstOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// FirstOfNextMonth is the 1st after t. The sign-up payment covers the time up
// to it, so it is a new plan's first monthly bill.
func FirstOfNextMonth(t time.Time) time.Time { return FirstOfMonth(t).AddDate(0, 1, 0) }

// Suspend stops billing from the next bill on.
func (s *Subscription) Suspend(reason, actor string) error {
	if s.Status != SubActive {
		return fmt.Errorf("%w: a %s plan cannot be suspended", ErrConflict, strings.ToLower(s.Status))
	}
	return s.set(SubSuspended, reason, actor)
}

// Resume restarts billing. Months that began while the plan was suspended are
// not billed afterwards. today is the date in the brand's time zone.
func (s *Subscription) Resume(reason, actor string, today time.Time) error {
	if s.Status != SubSuspended {
		return fmt.Errorf("%w: a %s plan cannot be resumed", ErrConflict, strings.ToLower(s.Status))
	}
	if s.NextBillOn.Before(FirstOfMonth(today)) || s.NextBillOn.Equal(FirstOfMonth(today)) {
		s.NextBillOn = FirstOfNextMonth(today)
	}
	return s.set(SubActive, reason, actor)
}

// Cancel ends the plan for good.
func (s *Subscription) Cancel(reason, actor string, now time.Time) error {
	if s.Status == SubCancelled {
		return fmt.Errorf("%w: the plan is already cancelled", ErrConflict)
	}
	s.CancelledAt = &now
	return s.set(SubCancelled, reason, actor)
}

func (s *Subscription) set(status, reason, actor string) error {
	if strings.TrimSpace(reason) == "" {
		return Invalid("reason is required")
	}
	s.Status, s.StatusReason, s.UpdatedBy = status, reason, actor
	return nil
}

// ChangePlan sets the plan billed from the next bill on. Bills already made are
// never touched.
func (s *Subscription) ChangePlan(p Price, actor string) error {
	if s.Status == SubCancelled {
		return fmt.Errorf("%w: the plan is cancelled", ErrConflict)
	}
	if p.CurrencyCode != s.CurrencyCode {
		return Invalid("the new plan is priced in %s, the current one in %s", p.CurrencyCode, s.CurrencyCode)
	}
	s.Price, s.UpdatedBy = p, actor
	return nil
}

// Promotion states.
const (
	PromotionDraft  = "DRAFT"
	PromotionActive = "ACTIVE"
	PromotionClosed = "CLOSED"
)

// Promotion is one approved version of a discount offer on the monthly plan.
type Promotion struct {
	ID             string     `json:"promotion_id"`
	TenantID       string     `json:"-"`
	BrandID        string     `json:"brand_id"`
	Code           string     `json:"code"`
	Version        int        `json:"promotion_version"`
	Name           string     `json:"name"`
	PercentBps     int        `json:"percent_bps"`
	MaxPaidCycles  int        `json:"max_paid_cycles"`
	ProductIDs     []string   `json:"product_ids"`
	Combinable     bool       `json:"combinable"`
	EnrolFrom      time.Time  `json:"enrol_from"`
	EnrolUntil     time.Time  `json:"enrol_until"`
	TermsReference string     `json:"terms_reference"`
	Status         string     `json:"status"`
	ApprovedBy     string     `json:"approved_by,omitempty"`
	ApprovedAt     *time.Time `json:"approved_at,omitempty"`
	CreatedBy      string     `json:"created_by"`
}

// Validate checks a new promotion's terms.
func (p *Promotion) Validate() error {
	switch {
	case p.BrandID == "":
		return Invalid("brand_id is required")
	case strings.TrimSpace(p.Code) == "" || strings.TrimSpace(p.Name) == "":
		return Invalid("code and name are required")
	case p.PercentBps < 1 || p.PercentBps > 9999:
		return Invalid("percent_bps must be 1 to 9999 (5000 is 50%%)")
	case p.MaxPaidCycles < 1:
		return Invalid("max_paid_cycles must be at least 1")
	case len(p.ProductIDs) == 0:
		return Invalid("product_ids must name the plans in the offer")
	case strings.TrimSpace(p.TermsReference) == "":
		return Invalid("terms_reference must name the approved terms")
	case !p.EnrolUntil.After(p.EnrolFrom):
		return Invalid("enrol_until must be after enrol_from")
	}
	return nil
}

// CanEnrol reports whether a plan may join the offer now.
func (p *Promotion) CanEnrol(s *Subscription, now time.Time) error {
	switch {
	case p.Status != PromotionActive:
		return fmt.Errorf("%w: the offer is not active", ErrNotEligible)
	case p.BrandID != s.BrandID:
		return fmt.Errorf("%w: the offer belongs to another brand", ErrNotEligible)
	case s.Status != SubActive:
		return fmt.Errorf("%w: the plan is not active", ErrNotEligible)
	case now.Before(p.EnrolFrom) || now.After(p.EnrolUntil):
		return fmt.Errorf("%w: the offer is not open today", ErrNotEligible)
	case !slices.Contains(p.ProductIDs, s.ProductID):
		return fmt.Errorf("%w: this plan is not part of the offer", ErrNotEligible)
	}
	return nil
}

// Enrolment states.
const (
	EnrolmentActive    = "ACTIVE"
	EnrolmentExhausted = "EXHAUSTED"
	EnrolmentEnded     = "ENDED"
)

// Enrolment is a plan's place in an offer, with its paid-cycle count.
type Enrolment struct {
	ID             string    `json:"enrolment_id"`
	SubscriptionID string    `json:"subscription_id"`
	Promotion      Promotion `json:"promotion"`
	Status         string    `json:"status"`
	EndReason      string    `json:"end_reason,omitempty"`
	PaidCycles     int       `json:"paid_cycles"`
	// Unpaid is the number of discounted invoices still waiting for payment.
	Unpaid int `json:"unpaid_cycles"`
}

// Discount is one offer applied to one plan charge.
type Discount struct {
	EnrolmentID      string
	Name             string
	AmountMinorUnits int64
}

// ChooseDiscounts picks what to take off one month's plan charge.
//
// The offer that saves the most wins. Offers are added together only when every
// one of them allows it, and only if together they save more. An offer gives
// nothing while an earlier discounted bill is unpaid, once its paid cycles are
// used, or on a plan outside it.
func ChooseDiscounts(s *Subscription, enrolments []Enrolment) ([]Discount, error) {
	base, err := money.New(s.AmountMinorUnits, s.CurrencyCode)
	if err != nil {
		return nil, err
	}
	var best *Discount
	var together []Discount
	var sum int64
	for _, e := range enrolments {
		if e.Status != EnrolmentActive || e.Unpaid > 0 || e.PaidCycles >= e.Promotion.MaxPaidCycles ||
			!slices.Contains(e.Promotion.ProductIDs, s.ProductID) {
			continue
		}
		off, err := base.Scale(int64(e.Promotion.PercentBps), 10000, money.RoundHalfUp)
		if err != nil {
			return nil, err
		}
		if off.MinorUnits <= 0 {
			continue
		}
		d := Discount{EnrolmentID: e.ID, Name: e.Promotion.Name, AmountMinorUnits: off.MinorUnits}
		if best == nil || d.AmountMinorUnits > best.AmountMinorUnits {
			best = &d
		}
		if e.Promotion.Combinable {
			together = append(together, d)
			sum += d.AmountMinorUnits
		}
	}
	if best == nil {
		return nil, nil
	}
	// Together they may never make the plan free.
	if len(together) > 1 && sum > best.AmountMinorUnits && sum < s.AmountMinorUnits {
		return together, nil
	}
	return []Discount{*best}, nil
}

// Bill run states.
const (
	RunPreparing      = "PREPARING"
	RunNeedsAttention = "NEEDS_ATTENTION"
	RunReady          = "READY"
	RunIssued         = "ISSUED"
)

// Run is one brand's monthly bill run.
type Run struct {
	ID          string     `json:"bill_run_id"`
	TenantID    string     `json:"-"`
	BrandID     string     `json:"brand_id"`
	PeriodStart time.Time  `json:"period_start"`
	Status      string     `json:"status"`
	CreatedBy   string     `json:"created_by"`
	ApprovedBy  string     `json:"approved_by,omitempty"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	Invoices    int        `json:"invoices"`
	Failed      int        `json:"failed"`
	Items       []RunItem  `json:"items,omitempty"`
}

// RunItem is one account in a run: its invoice, or why it has none.
type RunItem struct {
	AccountID       string `json:"account_id"`
	CurrencyCode    string `json:"currency_code"`
	InvoiceID       string `json:"invoice_id,omitempty"`
	InvoiceNumber   string `json:"invoice_number,omitempty"`
	InvoiceStatus   string `json:"invoice_status,omitempty"`
	TotalMinorUnits int64  `json:"total_minor_units"`
	Error           string `json:"error,omitempty"`
	EmailStatus     string `json:"email_status,omitempty"` // see BillEmail
	EmailReason     string `json:"email_reason,omitempty"`
}

// Settings say whether and how a brand is billed monthly, and who allowed it.
type Settings struct {
	TenantID   string `json:"-"`
	BrandID    string `json:"brand_id"`
	Timezone   string `json:"timezone"`
	Enabled    bool   `json:"enabled"`
	AutoIssue  bool   `json:"auto_issue"`
	ApprovedBy string `json:"approved_by"`
	Reason     string `json:"reason"`
}

// Today is the brand's date at now.
func (s *Settings) Today(now time.Time) (time.Time, error) {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil || s.Timezone == "" || s.Timezone == "Local" {
		return time.Time{}, Invalid("timezone must be an IANA name such as America/New_York")
	}
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC), nil
}

// Receipt kinds.
const (
	ReceiptSettlement       = "SETTLEMENT"
	ReceiptWriteOff         = "WRITE_OFF"
	ReceiptWriteOffReversal = "WRITE_OFF_REVERSAL" // a wrong write-off undone
	ReceiptRefund           = "REFUND"
	ReceiptReversal         = "REVERSAL" // the customer's bank took a payment back
)

// Receipt is settled money or a write-off against one invoice.
type Receipt struct {
	TenantID         string
	InvoiceID        string
	Kind             string
	Reference        string
	AmountMinorUnits int64
	CurrencyCode     string
	PaymentID        string // payments' payment_intent_id; empty for a write-off
	Reason           string
	EvidenceID       string
	CreatedBy        string
	OccurredAt       time.Time
}

// Invoice payment states.
const (
	Unpaid     = "UNPAID"
	PartlyPaid = "PARTLY_PAID"
	Paid       = "PAID"
	WrittenOff = "WRITTEN_OFF"
	Credited   = "CREDITED"
	Refunded   = "REFUNDED" // all of what was paid went back
)

// Balance is what an issued invoice still owes and how it got there. Due is the
// total with credit and debit notes applied.
type Balance struct {
	Due        int64
	Settled    int64 // less what was refunded or taken back by the bank
	WrittenOff int64
	Refunded   bool
}

// BillBalance is a Balance as staff see it before they act on a bill.
type BillBalance struct {
	InvoiceID     string `json:"invoice_id"`
	InvoiceNumber string `json:"invoice_number"`
	BrandID       string `json:"brand_id"`
	CurrencyCode  string `json:"currency_code"`
	Due           int64  `json:"due_minor_units"` // the total with credit and debit notes applied
	Settled       int64  `json:"paid_minor_units"`
	WrittenOff    int64  `json:"written_off_minor_units"`
	Owed          int64  `json:"owed_minor_units"`
	PaymentStatus string `json:"payment_status"`
	// Disputed is nil when dunning could not be asked: unknown, not "no".
	Disputed *bool `json:"disputed"`
}

func (b Balance) Outstanding() int64 { return b.Due - b.Settled - b.WrittenOff }

// Status names the balance. An invoice closed with any write-off is
// WRITTEN_OFF, never PAID, so it does not count as a paid discount cycle.
func (b Balance) Status() string {
	switch {
	case b.Outstanding() > 0 && b.Settled+b.WrittenOff == 0:
		return Unpaid
	case b.Outstanding() > 0:
		return PartlyPaid
	case b.WrittenOff > 0:
		return WrittenOff
	case b.Settled == 0 && b.Refunded:
		return Refunded
	case b.Settled == 0:
		return Credited // credit notes covered all of it
	default:
		return Paid
	}
}

// Prorate is the plan price for the rest of the month a customer joins in:
// price x days left (the joining day included) / days in the month. Joining on
// the 1st is the full price.
func Prorate(p Price, joinedOn time.Time) (amount int64, days, daysInMonth int, err error) {
	next := FirstOfNextMonth(joinedOn)
	daysInMonth = next.AddDate(0, 0, -1).Day()
	days = daysInMonth - joinedOn.Day() + 1
	m, err := money.New(p.AmountMinorUnits, p.CurrencyCode)
	if err != nil {
		return 0, 0, 0, err
	}
	m, err = m.Scale(int64(days), int64(daysInMonth), money.RoundHalfUp)
	return m.MinorUnits, days, daysInMonth, err
}
