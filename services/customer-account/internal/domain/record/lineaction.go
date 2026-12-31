package record

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Changes to a line, as ordering names them.
const (
	LineSuspend    = "SUSPEND"
	LineResume     = "RESUME"
	LineChangeSIM  = "CHANGE_SIM"
	LineChangePlan = "CHANGE_PLAN"
	LineTurnOff    = "TURN_OFF"

	LineChangeNumber = "CHANGE_NUMBER"
)

var (
	ErrNotOpen       = errors.New("the identity check has ended: check the customer again")
	ErrLinesNo       = errors.New("you may not change lines")
	ErrNeedsCustomer = errors.New("a new SIM, plan or number and the eSIM code need the customer: check their identity with an emailed code or a line PIN first")
	ErrNoLine        = errors.New("the customer has no such line")
	ErrLineChange    = errors.New("this change is not possible now")
	ErrLineService   = errors.New("the line could not be read or changed right now")
	ErrUsage         = errors.New("the carrier could not say what the line used; try again in a few minutes")
	ErrCode          = errors.New("the carrier could not give the eSIM code; try again in a few minutes")
	ErrLineEvidence  = errors.New("the change could not be recorded in the evidence ledger, so it was not made")
)

// LineAction is a change to a line, for the page. SIM numbers are masked.
type LineAction struct {
	ID          string     `json:"line_action_id"`
	SIMID       string     `json:"sim_id"`
	Kind        string     `json:"kind"`
	Reason      string     `json:"reason"`
	MSISDN      string     `json:"msisdn"`
	SIM         string     `json:"masked_iccid"`
	NewSIM      string     `json:"new_masked_iccid,omitempty"`
	PlanName    string     `json:"plan_name,omitempty"`
	NewMSISDN   string     `json:"new_msisdn,omitempty"`
	Status      string     `json:"status"`
	Note        string     `json:"note,omitempty"`
	ProviderRef string     `json:"provider_reference,omitempty"`
	CheckMethod string     `json:"check_method"`
	RequestedBy string     `json:"requested_by"`
	RequestedAt time.Time  `json:"requested_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

// LineFacts is what ordering knows of one line. It never leaves this service.
type LineFacts struct {
	Status     string   `json:"status"`
	OpenAction string   `json:"open_action"`
	References []string `json:"line_references"`
}

// Quantity is an exact decimal amount in the carrier's own unit.
type Quantity struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

// Allowance is one allowance of a line as the carrier counts it.
type Allowance struct {
	Category  string     `json:"category"`
	Scope     string     `json:"scope"`
	Limit     Quantity   `json:"limit"`
	Used      Quantity   `json:"used"`
	Remaining Quantity   `json:"remaining"`
	Blocked   bool       `json:"blocked"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// LineUsage is what the carrier counted on a line at ReadAt.
type LineUsage struct {
	ReadAt     time.Time   `json:"read_at"`
	Allowances []Allowance `json:"buckets"`
}

// ESIMCode is the picture a phone scans to install the line's eSIM. It is shown
// to staff once and never kept.
type ESIMCode struct {
	MediaType string `json:"media_type"`
	Image     []byte `json:"image_base64"`
}

var postalCode = regexp.MustCompile(`^[0-9]{5}$`)

// NewPlan is what the line would pay after a plan change, before tax.
type NewPlan struct {
	PlanName      string   `json:"plan_name"`
	Monthly       int64    `json:"monthly_minor_units"`
	CurrencyCode  string   `json:"currency_code"`
	From          string   `json:"from"`
	OffersThatEnd []string `json:"offers_that_end"`
}

// LinePlan is what billing has for one line.
type LinePlan struct {
	Plan          *Plan    `json:"plan"`
	NewPlan       *NewPlan `json:"new_plan"`
	MissedPayment bool     `json:"suspended_for_missed_payment"`
}

// LineRequest is one change that staff ask for.
type LineRequest struct {
	RequestKey  string `json:"request_key"`
	SIMID       string `json:"sim_id"`
	Kind        string `json:"kind"`
	Reason      string `json:"reason"`
	NewSIMType  string `json:"new_sim_type,omitempty"`
	NewICCID    string `json:"new_iccid,omitempty"`
	ProductID   string `json:"product_id,omitempty"`
	PriceRuleID string `json:"price_rule_id,omitempty"`
	// PostalCode is the area a new number is picked from.
	PostalCode string `json:"postal_code,omitempty"`
	// ToldMonthly and ToldCurrency are the new price the customer agreed to. The
	// change is refused when the price is not that any more.
	ToldMonthly  int64  `json:"told_monthly_minor_units,omitempty"`
	ToldCurrency string `json:"told_currency_code,omitempty"`

	// Filled in by the service, never by the caller.
	PlanName       string `json:"plan_name,omitempty"`
	SubscriptionID string `json:"subscription_id,omitempty"`
	CheckID        string `json:"check_id,omitempty"`
	CheckMethod    string `json:"check_method,omitempty"`
	Actor          string `json:"actor,omitempty"`
}

// Allow checks a request against the identity check it is made on.
func (r *LineRequest) Allow(c *Check) error {
	reason, err := CleanReason(r.Reason)
	if err != nil {
		return err
	}
	r.Reason = reason
	if r.RequestKey == "" {
		return fmt.Errorf("%w: request_key is required", ErrInvalid)
	}
	if (r.Kind == LineChangeSIM || r.Kind == LineChangePlan || r.Kind == LineChangeNumber) && c.Method == WithoutCustomer {
		return ErrNeedsCustomer
	}
	if r.Kind == LineChangePlan && (r.ProductID == "" || r.PriceRuleID == "") {
		return fmt.Errorf("%w: choose the new plan", ErrInvalid)
	}
	if r.Kind == LineChangeNumber && !postalCode.MatchString(r.PostalCode) {
		return fmt.Errorf("%w: give the five-digit ZIP code of the area for the new number", ErrInvalid)
	}
	return nil
}

// AllowPlan checks a request against what billing has for the line.
func (r *LineRequest) AllowPlan(p *LinePlan) error {
	switch {
	case r.Kind == LineResume && p.MissedPayment:
		return fmt.Errorf("%w: the line is suspended for a missed payment. Take the payment first; see Missed payments", ErrLineChange)
	case r.Kind != LineChangePlan:
	case p.Plan == nil:
		return fmt.Errorf("%w: billing has no monthly plan for this line, so the new price could not be charged. Start its plan in Billing first", ErrLineChange)
	case p.NewPlan == nil:
		return ErrLineService
	case r.ToldMonthly != p.NewPlan.Monthly || !strings.EqualFold(r.ToldCurrency, p.NewPlan.CurrencyCode):
		return fmt.Errorf("%w: the price of the new plan has changed. Tell the customer the new price first", ErrLineChange)
	}
	return nil
}
