package recurring

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/money"
)

// Why a customer is refunded.
const (
	CaseNoService        = "NO_SERVICE" // never provided and never available; unused is not enough
	CasePartService      = "PART_SERVICE"
	CaseActivationFailed = "ACTIVATION_FAILED"
	CaseCancelled        = "CANCELLED"
	// CaseGuarantee is a promise to give the plan's price back to a customer who
	// cancels within so many days of starting. Using the service does not end it.
	CaseGuarantee = "GUARANTEE"
	CaseOther     = "OTHER"
)

// What a rule gives back.
const (
	PaysFull       = "FULL"
	PaysUnusedDays = "UNUSED_DAYS"
	PaysPercent    = "PERCENT"
	PaysNone       = "NONE"
)

// Refund states. Only PAID changes the bill.
const (
	RefundPending  = "PENDING"
	RefundApproved = "APPROVED" // decided; payments has not confirmed the money yet
	RefundPaid     = "PAID"
	RefundFailed   = "FAILED"
	RefundRejected = "REJECTED"
)

var refundCases = []string{CaseNoService, CasePartService, CaseActivationFailed, CaseCancelled, CaseGuarantee, CaseOther}

// RefundRule is one line of a tenant's policy. A rule that names products beats
// one for every product.
type RefundRule struct {
	Case          string   `json:"case"`
	ProductIDs    []string `json:"product_ids,omitempty"`
	Pays          string   `json:"pays"`
	PercentBps    int      `json:"percent_bps,omitempty"`
	WithinDays    int      `json:"within_days,omitempty"` // of the payment, 0 is no limit; for GUARANTEE, from the plan's start to its cancellation
	ProofRequired bool     `json:"proof_required,omitempty"`
}

// RefundPolicy is one version of a brand's refund terms. Dates are YYYY-MM-DD.
type RefundPolicy struct {
	ID                   string       `json:"policy_id"`
	TenantID             string       `json:"-"`
	BrandID              string       `json:"brand_id"`
	Version              int          `json:"policy_version"`
	EffectiveFrom        string       `json:"effective_from"`
	Rules                []RefundRule `json:"rules"`
	Disclosure           string       `json:"disclosure"`
	TermsReference       string       `json:"terms_reference"`
	SecondPersonRequired bool         `json:"second_person_required"`
	PublishedBy          string       `json:"published_by"`
	Reason               string       `json:"reason"`
	WithdrawnBy          string       `json:"withdrawn_by,omitempty"`
	WithdrawnReason      string       `json:"withdrawn_reason,omitempty"`
	WithdrawnAt          *time.Time   `json:"withdrawn_at,omitempty"`
	CreatedAt            time.Time    `json:"created_at"`
}

// Validate checks the terms against today, the brand's date: terms start on a
// later day, never on one that has begun.
func (p *RefundPolicy) Validate(today time.Time) error {
	from, err := time.Parse(time.DateOnly, p.EffectiveFrom)
	switch {
	case err != nil:
		return Invalid("effective_from must be a date such as 2027-01-31")
	case !from.After(today):
		return Invalid("effective_from must be after today, %s", today.Format(time.DateOnly))
	case strings.TrimSpace(p.Disclosure) == "":
		return Invalid("disclosure is required: the words the customer is shown")
	case strings.TrimSpace(p.TermsReference) == "":
		return Invalid("terms_reference is required")
	case strings.TrimSpace(p.Reason) == "":
		return Invalid("reason is required")
	case len(p.Rules) == 0:
		return Invalid("at least one rule is required")
	}
	seen := map[string]bool{}
	for i, r := range p.Rules {
		n := i + 1
		switch {
		case !slices.Contains(refundCases, r.Case):
			return Invalid("rule %d: case must be one of %s", n, strings.Join(refundCases, ", "))
		case !slices.Contains([]string{PaysFull, PaysUnusedDays, PaysPercent, PaysNone}, r.Pays):
			return Invalid("rule %d: pays must be FULL, UNUSED_DAYS, PERCENT or NONE", n)
		case r.Pays == PaysPercent && (r.PercentBps < 1 || r.PercentBps > 10000):
			return Invalid("rule %d: percent_bps must be 1 to 10000", n)
		case r.Pays != PaysPercent && r.PercentBps != 0:
			return Invalid("rule %d: percent_bps belongs to PERCENT only", n)
		case r.Case == CaseGuarantee && r.WithinDays == 0:
			return Invalid("rule %d: GUARANTEE needs within_days", n)
		case r.WithinDays < 0:
			return Invalid("rule %d: within_days cannot be negative", n)
		}
		products := r.ProductIDs
		if len(products) == 0 {
			products = []string{""}
		}
		for _, id := range products {
			if len(r.ProductIDs) > 0 && uuid.Validate(id) != nil {
				return Invalid("rule %d: product_ids must be UUIDs", n)
			}
			if key := r.Case + "|" + strings.ToLower(id); seen[key] {
				return Invalid("rule %d: the same case and product are already covered", n)
			} else {
				seen[key] = true
			}
		}
	}
	return nil
}

func (p *RefundPolicy) rule(refundCase, productID string) *RefundRule {
	var general *RefundRule
	for i := range p.Rules {
		switch r := &p.Rules[i]; {
		case r.Case != refundCase:
		case len(r.ProductIDs) == 0:
			general = r
		case slices.ContainsFunc(r.ProductIDs, func(id string) bool { return strings.EqualFold(id, productID) }):
			return r
		}
	}
	return general
}

// BillLine is what a bill charged for one plan or product, its discounts and tax
// included.
type BillLine struct {
	SubscriptionID   string
	ProductID        string
	AmountMinorUnits int64
	From, To         *time.Time // the days it covers, both included
}

// RefundAsk is what the rules need to know about one refund.
type RefundAsk struct {
	Case           string
	SubscriptionID string     // empty is the whole bill
	ServiceEndedOn *time.Time // the last day the customer had service
	DaysSincePaid  int
	// CancelledAfter is, per cancelled plan, the days from its start to its
	// cancellation. A plan still running is not in it.
	CancelledAfter map[string]int
}

// inTime answers whether a rule still covers a line. A guarantee runs to the
// cancellation, whenever the refund itself is asked for.
func (r *RefundRule) inTime(ask RefundAsk, l BillLine) bool {
	if r.Case == CaseGuarantee {
		after, cancelled := ask.CancelledAfter[l.SubscriptionID]
		return cancelled && after <= r.WithinDays
	}
	return r.WithinDays == 0 || ask.DaysSincePaid <= r.WithinDays
}

// Allowed is the most the policy gives back of a bill, tax included, and whether
// it asks for proof. No policy, or no rule for the case, gives nothing: staff may
// still refund as an exception.
func (p *RefundPolicy) Allowed(ask RefundAsk, lines []BillLine, total int64, currency string) (int64, bool, error) {
	proof := ask.Case == CaseNoService
	if p == nil {
		return 0, proof, nil
	}
	var sum int64
	for _, l := range lines {
		if ask.SubscriptionID != "" && l.SubscriptionID != ask.SubscriptionID {
			continue
		}
		r := p.rule(ask.Case, l.ProductID)
		if r == nil || r.Pays == PaysNone || !r.inTime(ask, l) {
			continue
		}
		proof = proof || r.ProofRequired
		part, whole := int64(1), int64(1)
		switch r.Pays {
		case PaysPercent:
			part, whole = int64(r.PercentBps), 10000
		case PaysUnusedDays:
			if l.From == nil || l.To == nil {
				continue
			}
			if ask.ServiceEndedOn == nil {
				return 0, proof, Invalid("service_ended_on is required: this policy gives back the unused days")
			}
			whole = days(*l.From, *l.To) + 1
			part = min(max(days(*ask.ServiceEndedOn, *l.To), 0), whole)
		}
		m, err := scale(l.AmountMinorUnits, part, whole, currency)
		if err != nil {
			return 0, proof, err
		}
		sum += m
	}
	return max(min(sum, total), 0), proof, nil
}

func days(from, to time.Time) int64 { return int64(to.Sub(from).Hours() / 24) }

func scale(amount, part, whole int64, currency string) (int64, error) {
	m, err := money.New(amount, currency)
	if err != nil {
		return 0, err
	}
	m, err = m.Scale(part, whole, money.RoundHalfUp)
	return m.MinorUnits, err
}

// CreditTax is the tax inside a credit of credit minor units, so that credits
// adding up to the whole bill carry exactly the bill's tax.
func CreditTax(credit, creditedBefore, taxBefore, billTax, billTotal int64, currency string) (int64, error) {
	if billTotal <= 0 {
		return 0, nil
	}
	upTo, err := scale(billTax, min(creditedBefore+credit, billTotal), billTotal, currency)
	return max(min(upTo-taxBefore, credit-1), 0), err
}

// BillPayment is settled money on a bill and what refunds have not taken.
type BillPayment struct {
	PaymentID string    `json:"payment_id"`
	Amount    int64     `json:"amount_minor_units"`
	Left      int64     `json:"refundable_minor_units"`
	PaidAt    time.Time `json:"paid_at"`
}

type BillRefund struct {
	ID              string     `json:"bill_refund_id"`
	TenantID        string     `json:"-"`
	BrandID         string     `json:"brand_id"`
	Region          string     `json:"-"`
	InvoiceID       string     `json:"invoice_id"`
	InvoiceNumber   string     `json:"invoice_number"`
	PaymentID       string     `json:"payment_id"`
	SubscriptionID  string     `json:"subscription_id,omitempty"`
	Reference       string     `json:"-"`
	Case            string     `json:"case"`
	PolicyID        string     `json:"policy_id,omitempty"`
	Allowed         int64      `json:"allowed_minor_units"`
	Amount          int64      `json:"amount_minor_units"`
	CurrencyCode    string     `json:"currency_code"`
	ServiceEndedOn  string     `json:"service_ended_on,omitempty"`
	Reason          string     `json:"reason"`
	Proof           string     `json:"proof,omitempty"`
	ExceptionReason string     `json:"exception_reason,omitempty"`
	Status          string     `json:"status"`
	StatusNote      string     `json:"status_note,omitempty"`
	RequestedBy     string     `json:"requested_by"`
	DecidedBy       string     `json:"decided_by,omitempty"`
	DecidedAt       *time.Time `json:"decided_at,omitempty"`
	DecisionNote    string     `json:"decision_note,omitempty"`
	EvidenceID      string     `json:"evidence_id,omitempty"`
	CreditNoteID    string     `json:"credit_note_id,omitempty"`
	PaidAt          *time.Time `json:"paid_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// RefundKey is how payments knows a bill refund: sending one twice moves the
// money once.
const RefundKey = "bill-refund:"

// RefundQuote is what the policy gives before anyone asks for it.
type RefundQuote struct {
	Allowed       int64         `json:"allowed_minor_units"`
	CurrencyCode  string        `json:"currency_code"`
	ProofRequired bool          `json:"proof_required"`
	PolicyID      string        `json:"policy_id,omitempty"`
	PolicyVersion int           `json:"policy_version,omitempty"`
	Disclosure    string        `json:"disclosure,omitempty"`
	Payments      []BillPayment `json:"payments"`
}

func KnownRefundCase(c string) bool { return slices.Contains(refundCases, c) }
