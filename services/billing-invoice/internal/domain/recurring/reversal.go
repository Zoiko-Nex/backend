package recurring

import (
	"errors"
	"strings"
	"time"
)

// Payment reversal states. Payments reports that the bank took the money back;
// it does not report who won, so a person records that.
const (
	ReversalOpen        = "OPEN"
	ReversalCustomerWon = "CUSTOMER_WON" // the money is gone
	ReversalTenantWon   = "TENANT_WON"   // the payment stands
)

// What becomes of a bill whose payment is gone.
const (
	BillOwed   = "OWED"   // the customer still owes it
	BillClosed = "CLOSED" // a credit note takes it off; nothing is owed
)

const (
	MonthKept      = "KEEP"
	MonthGivenBack = "GIVE_BACK"
)

// ErrRefundBlocked stops a refund that could pay the customer twice.
var ErrRefundBlocked = errors.New("no refund is possible now")

// ErrUnchecked means another service did not answer whether something may go on.
var ErrUnchecked = errors.New("could not be checked")

type Reversal struct {
	ID            string     `json:"reversal_id"`
	TenantID      string     `json:"-"`
	BrandID       string     `json:"brand_id"`
	Region        string     `json:"-"`
	InvoiceID     string     `json:"invoice_id"`
	InvoiceNumber string     `json:"invoice_number"`
	PaymentID     string     `json:"payment_id"`
	Reference     string     `json:"reference"`
	Amount        int64      `json:"amount_minor_units"`
	CurrencyCode  string     `json:"currency_code"`
	ReportedAt    time.Time  `json:"reported_at"`
	Status        string     `json:"status"`
	Bill          string     `json:"bill,omitempty"`
	DiscountMonth string     `json:"discount_month,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	DecidedBy     string     `json:"decided_by,omitempty"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
	EvidenceID    string     `json:"evidence_id,omitempty"`
	CreditNoteID  string     `json:"credit_note_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// ReversalDecision is what the tenant decides. The discount month stays used
// unless the tenant says otherwise.
type ReversalDecision struct {
	Outcome       string `json:"outcome"`
	Bill          string `json:"bill"`
	DiscountMonth string `json:"discount_month"`
	Reason        string `json:"reason"`
}

func (d *ReversalDecision) Check() error {
	won := d.Outcome == ReversalCustomerWon
	switch {
	case !won && d.Outcome != ReversalTenantWon:
		return Invalid("outcome must be CUSTOMER_WON or TENANT_WON")
	case strings.TrimSpace(d.Reason) == "":
		return Invalid("reason is required")
	case !won && (d.Bill != "" || d.DiscountMonth != ""):
		return Invalid("bill and discount_month belong to CUSTOMER_WON: otherwise the payment stands and nothing changes")
	case won && d.Bill != BillOwed && d.Bill != BillClosed:
		return Invalid("bill must be OWED or CLOSED")
	case d.DiscountMonth != "" && d.DiscountMonth != MonthKept && d.DiscountMonth != MonthGivenBack:
		return Invalid("discount_month must be KEEP or GIVE_BACK")
	case d.DiscountMonth == MonthGivenBack && d.Bill != BillClosed:
		return Invalid("the discount month can be given back only when the bill is CLOSED: a bill still owed uses it")
	}
	if won && d.DiscountMonth == "" {
		d.DiscountMonth = MonthKept
	}
	return nil
}
