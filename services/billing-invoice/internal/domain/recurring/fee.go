package recurring

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// What a fee is for. A fee with no published rule is off.
const (
	FeeActivation       = "ACTIVATION"
	FeeSIMCard          = "SIM_CARD"
	FeeStandardDelivery = "STANDARD_DELIVERY"
	FeeExpressDelivery  = "EXPRESS_DELIVERY"
	FeeLatePayment      = "LATE_PAYMENT"
	FeeReactivation     = "REACTIVATION"
	FeeSIMReplacement   = "SIM_REPLACEMENT"
	FeeRestocking       = "RESTOCKING"
)

var FeeTypes = []string{FeeActivation, FeeSIMCard, FeeStandardDelivery, FeeExpressDelivery, FeeLatePayment, FeeReactivation,
	FeeSIMReplacement, FeeRestocking}

// A rule either charges, or promises customers that the fee is free. A promise
// is not the same as off: it beats any charge, now and for later rules.
const (
	FeeCharges  = "CHARGE"
	FeePromised = "PROMISED_FREE"
)

const (
	FeeDraft     = "DRAFT"
	FeeReview    = "REVIEW"
	FeePublished = "PUBLISHED"
	FeeSuspended = "SUSPENDED"
	FeeRetired   = "RETIRED"
)

const (
	FeePending = "PENDING" // goes on the next monthly bill
	FeeBilled  = "BILLED"
	FeeWaived  = "WAIVED"
)

// LineFee marks a fee on a bill.
const LineFee = "FEE"

// Why nothing is charged.
const (
	NoFeeOff           = "OFF"
	NoFeePromised      = "PROMISED_FREE"
	NoFeeNoLegalReview = "NO_LEGAL_REVIEW"
	NoFeeLegalExpired  = "LEGAL_REVIEW_EXPIRED"
	NoFeeMixedPlans    = "PLANS_HAVE_DIFFERENT_RULES"
	NoFeeNotLate       = "NOT_LATE_YET"
	NoFeeNothingOwed   = "NOTHING_TO_CHARGE"
)

// SignOff is who agreed to a rule, when, and where that is recorded.
type SignOff struct {
	By        string `json:"by"`
	On        string `json:"on"`
	Reference string `json:"reference"`
}

// LegalReview clears a fee for one state. A state without one is not charged.
type LegalReview struct {
	Jurisdiction  string `json:"jurisdiction_code"` // such as US-NY
	By            string `json:"by"`
	On            string `json:"on"`
	Source        string `json:"source"`
	ValidUntil    string `json:"valid_until"`
	MaxMinorUnits int64  `json:"max_minor_units,omitempty"` // the most the law allows; 0 is no limit found
}

// FeeTerms never change once written: new terms are a new version.
type FeeTerms struct {
	ProductIDs       []string      `json:"product_ids,omitempty"` // empty is every plan
	AmountMinorUnits int64         `json:"amount_minor_units,omitempty"`
	PercentBps       int           `json:"percent_bps,omitempty"` // of what is overdue; late payment only
	MaxMinorUnits    int64         `json:"max_minor_units,omitempty"`
	CurrencyCode     string        `json:"currency_code,omitempty"`
	GraceDays        *int          `json:"grace_days,omitempty"` // after the due date; late payment only
	Refundable       bool          `json:"refundable,omitempty"`
	Label            string        `json:"label"` // on the bill
	Disclosure       string        `json:"disclosure"`
	TermsReference   string        `json:"terms_reference"`
	SellerLegalName  string        `json:"seller_legal_name,omitempty"`
	TaxCategory      string        `json:"tax_category,omitempty"`
	Commercial       SignOff       `json:"commercial_sign_off"`
	Finance          SignOff       `json:"finance_sign_off"`
	Legal            []LegalReview `json:"legal_reviews,omitempty"`
}

type FeeRule struct {
	ID            string `json:"fee_rule_id"`
	TenantID      string `json:"-"`
	BrandID       string `json:"brand_id"`
	Type          string `json:"fee_type"`
	Version       int    `json:"rule_version"`
	Kind          string `json:"kind"`
	EffectiveFrom string `json:"effective_from"`
	FeeTerms
	Status       string     `json:"status"`
	CreatedBy    string     `json:"created_by"`
	PublishedBy  string     `json:"published_by,omitempty"`
	PublishedAt  *time.Time `json:"published_at,omitempty"`
	RetiredOn    string     `json:"retired_on,omitempty"`
	StatusBy     string     `json:"status_by,omitempty"`
	StatusReason string     `json:"status_reason,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// State is Status with a published rule split by its start: FUTURE or ACTIVE.
func (r *FeeRule) State(today string) string {
	switch {
	case r.Status != FeePublished:
		return r.Status
	case r.EffectiveFrom > today:
		return "FUTURE"
	}
	return "ACTIVE"
}

// ValidateDraft checks what a rule says. What is still missing before it may be
// published is Missing's to say.
func (r *FeeRule) ValidateDraft() error {
	late := r.Type == FeeLatePayment
	switch {
	case !slices.Contains(FeeTypes, r.Type):
		return Invalid("fee_type must be one of %s", strings.Join(FeeTypes, ", "))
	case r.Kind != FeeCharges && r.Kind != FeePromised:
		return Invalid("kind must be CHARGE or PROMISED_FREE")
	case !isDate(r.EffectiveFrom):
		return Invalid("effective_from must be a date such as 2027-01-31")
	case r.AmountMinorUnits < 0 || r.PercentBps < 0 || r.PercentBps > 10000 || r.MaxMinorUnits < 0 || (r.GraceDays != nil && *r.GraceDays < 0):
		return Invalid("amounts, percent_bps and grace_days cannot be negative, and percent_bps is at most 10000")
	case r.Kind == FeePromised && (r.AmountMinorUnits != 0 || r.PercentBps != 0):
		return Invalid("a PROMISED_FREE fee has no amount")
	case r.AmountMinorUnits != 0 && r.PercentBps != 0:
		return Invalid("give amount_minor_units or percent_bps, not both")
	case !late && (r.PercentBps != 0 || r.GraceDays != nil):
		return Invalid("percent_bps and grace_days belong to LATE_PAYMENT only")
	case slices.ContainsFunc(r.ProductIDs, func(id string) bool { return uuid.Validate(id) != nil }):
		return Invalid("product_ids must be UUIDs")
	}
	return nil
}

// Missing lists what stops the rule from being published, each by its field.
func (r *FeeRule) Missing(today string) []string {
	var out []string
	need := func(ok bool, what string) {
		if !ok {
			out = append(out, what)
		}
	}
	filled := func(v string) bool { return strings.TrimSpace(v) != "" }
	signed := func(s SignOff) bool { return filled(s.By) && filled(s.Reference) && isDate(s.On) && s.On <= today }
	need(r.EffectiveFrom > today, "effective_from: must be after today")
	need(filled(r.Label), "label: the words on the bill")
	need(filled(r.Disclosure), "disclosure: the words the customer is shown before paying")
	need(filled(r.TermsReference), "terms_reference")
	need(signed(r.Commercial), "commercial_sign_off: by, on and reference")
	if r.Kind == FeePromised {
		return out
	}
	need(r.AmountMinorUnits > 0 || r.PercentBps > 0, "amount_minor_units or percent_bps")
	need(r.PercentBps == 0 || r.MaxMinorUnits > 0, "max_minor_units: a percentage needs a limit")
	need(len(r.CurrencyCode) == 3, "currency_code")
	need(filled(r.SellerLegalName), "seller_legal_name: the company that sells to the customer")
	need(filled(r.TaxCategory), "tax_category")
	need(signed(r.Finance), "finance_sign_off: by, on and reference")
	if r.Type == FeeLatePayment {
		need(r.GraceDays != nil, "grace_days")
		need(len(r.ProductIDs) > 0, "product_ids: name the plans, because a prepaid plan that ran out is not a debt")
	}
	need(len(r.Legal) > 0, "legal_reviews: at least one state")
	seen := map[string]bool{}
	for _, l := range r.Legal {
		need(filled(l.Jurisdiction) && filled(l.By) && filled(l.Source) && isDate(l.On) && l.On <= today && isDate(l.ValidUntil) &&
			l.ValidUntil >= r.EffectiveFrom && l.MaxMinorUnits >= 0, "legal_reviews "+l.Jurisdiction+": jurisdiction_code, by, on, source and a valid_until after the start")
		need(l.MaxMinorUnits == 0 || r.AmountMinorUnits <= l.MaxMinorUnits, "legal_reviews "+l.Jurisdiction+": the amount is over the legal limit")
		need(!seen[l.Jurisdiction], "legal_reviews "+l.Jurisdiction+": given twice")
		seen[l.Jurisdiction] = true
	}
	return out
}

func isDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

func (r *FeeRule) covers(productID string) bool {
	return len(r.ProductIDs) == 0 || slices.ContainsFunc(r.ProductIDs, func(id string) bool { return strings.EqualFold(id, productID) })
}

// PickFee answers the rule for one plan, or why nothing is charged. joined is the
// day the customer took the plan: later rules never reach back to them, except to
// make a fee free. on is the day the thing happened.
func PickFee(rules []FeeRule, feeType, productID, jurisdiction, joined, on string) (*FeeRule, string) {
	if PromiseFor(rules, feeType, productID, joined, on) != nil {
		return nil, NoFeePromised
	}
	var best *FeeRule
	for i := range rules {
		r := &rules[i]
		if r.Type != feeType || r.PublishedAt == nil || !r.covers(productID) {
			continue
		}
		if r.Kind == FeePromised || r.EffectiveFrom > joined {
			continue
		}
		specific := len(r.ProductIDs) > 0
		if best == nil || (specific && len(best.ProductIDs) == 0) || (specific == (len(best.ProductIDs) > 0) && r.Version > best.Version) {
			best = r
		}
	}
	// A suspended or retired rule does not hand over to an older one.
	if best == nil || best.Status != FeePublished {
		return nil, NoFeeOff
	}
	l := best.legal(jurisdiction)
	switch {
	case l == nil:
		return nil, NoFeeNoLegalReview
	case l.ValidUntil < on:
		return nil, NoFeeLegalExpired
	}
	return best, ""
}

// PromiseFor is the promise that keeps a fee free, if there is one. One the
// customer joined under stands after it is retired.
func PromiseFor(rules []FeeRule, feeType, productID, joined, on string) *FeeRule {
	for i := range rules {
		r := &rules[i]
		if r.Kind == FeePromised && r.Type == feeType && r.PublishedAt != nil && r.covers(productID) && r.EffectiveFrom <= on &&
			(r.Status == FeePublished || (r.EffectiveFrom <= joined && joined < r.RetiredOn)) {
			return r
		}
	}
	return nil
}

func KnownFee(t string) bool { return slices.Contains(FeeTypes, t) }

func (r *FeeRule) legal(jurisdiction string) *LegalReview {
	for i := range r.Legal {
		if strings.EqualFold(r.Legal[i].Jurisdiction, jurisdiction) {
			return &r.Legal[i]
		}
	}
	return nil
}

// Amount is the fee in one state. base is what is overdue, for a percentage.
func (r *FeeRule) Amount(base int64, jurisdiction string) (int64, error) {
	amount := r.AmountMinorUnits
	if r.PercentBps > 0 {
		var err error
		if amount, err = scale(base, int64(r.PercentBps), 10000, r.CurrencyCode); err != nil {
			return 0, err
		}
	}
	if limit := r.Limit(jurisdiction); limit > 0 {
		amount = min(amount, limit)
	}
	return amount, nil
}

// Limit is the lower of the tenant's own limit and the state's; 0 is none.
func (r *FeeRule) Limit(jurisdiction string) int64 {
	limit := r.MaxMinorUnits
	if l := r.legal(jurisdiction); l != nil && l.MaxMinorUnits > 0 && (limit == 0 || l.MaxMinorUnits < limit) {
		limit = l.MaxMinorUnits
	}
	return limit
}

// FeeCharge is one fee for one thing that happened.
type FeeCharge struct {
	ID             string    `json:"fee_charge_id"`
	TenantID       string    `json:"-"`
	BrandID        string    `json:"brand_id"`
	Region         string    `json:"-"`
	AccountID      string    `json:"account_id"`
	CustomerID     string    `json:"customer_id"`
	SubscriptionID string    `json:"subscription_id"`
	RuleID         string    `json:"fee_rule_id"`
	Type           string    `json:"fee_type"`
	EventReference string    `json:"event_reference"`
	OccurredAt     time.Time `json:"occurred_at"`
	LateInvoiceID  string    `json:"late_invoice_id,omitempty"`
	Jurisdiction   string    `json:"jurisdiction_code"`
	Label          string    `json:"label"`
	TaxCategory    string    `json:"tax_category"`
	Refundable     bool      `json:"refundable"`
	Base           int64     `json:"base_minor_units,omitempty"`
	Amount         int64     `json:"amount_minor_units"`
	Tax            int64     `json:"tax_minor_units"`
	CurrencyCode   string    `json:"currency_code"`
	Status         string    `json:"status"`
	InvoiceID      string    `json:"invoice_id,omitempty"`
	EvidenceID     string    `json:"evidence_id"`
	WaivedBy       string    `json:"waived_by,omitempty"`
	WaivedReason   string    `json:"waived_reason,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// FeeOutcome is the answer to one event: a charge, or why there is none.
type FeeOutcome struct {
	Charged bool       `json:"charged"`
	Reason  string     `json:"reason,omitempty"`
	Fee     *FeeCharge `json:"fee,omitempty"`
}

// FeeQuote is one fee as a new customer is shown it. An OFF fee is not listed.
type FeeQuote struct {
	Type          string `json:"fee_type"`
	Free          bool   `json:"free"`
	Amount        int64  `json:"amount_minor_units"`
	PercentBps    int    `json:"percent_bps,omitempty"`
	MaxMinorUnits int64  `json:"max_minor_units,omitempty"`
	GraceDays     *int   `json:"grace_days,omitempty"`
	CurrencyCode  string `json:"currency_code,omitempty"`
	Label         string `json:"label"`
	Disclosure    string `json:"disclosure"`
	RuleID        string `json:"fee_rule_id"`
	Version       int    `json:"rule_version"`
}
