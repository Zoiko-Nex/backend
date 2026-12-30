package recurring

import "time"

// CustomerBill is a bill as the customer page shows it.
type CustomerBill struct {
	InvoiceID     string     `json:"invoice_id"`
	InvoiceNumber string     `json:"invoice_number"`
	Status        string     `json:"status"`
	PaymentStatus string     `json:"payment_status"`
	Total         int64      `json:"total_minor_units"`
	Outstanding   int64      `json:"outstanding_minor_units"` // 0 unless the bill is issued
	CurrencyCode  string     `json:"currency_code"`
	IssuedAt      *time.Time `json:"issued_at,omitempty"`
	DueDate       *time.Time `json:"due_date,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// UnpaidBill is what the missed-payment schedule needs to know about a bill.
type UnpaidBill struct {
	InvoiceID     string `json:"invoice_id"`
	InvoiceNumber string `json:"invoice_number"`
	AccountID     string `json:"account_id"`
	CustomerID    string `json:"customer_id"`
	Region        string `json:"data_residency_region"`
	Outstanding   int64  `json:"outstanding_minor_units"`
	CurrencyCode  string `json:"currency_code"`
	// IssuedAt is when the bill was really issued. A monthly bill is dated the
	// 1st even when it was approved days later. After a bank reversal or
	// an undone write-off it is when the customer owed the bill again.
	IssuedAt time.Time    `json:"issued_at"`
	DueDate  *time.Time   `json:"due_date"`
	Plans    []BilledPlan `json:"plans"`
}

type BilledPlan struct {
	SubscriptionID string `json:"subscription_id"`
	LineReference  string `json:"line_reference"`
	PlanName       string `json:"plan_name"`
	Status         string `json:"status"`
	// MissedPayment: the plan is suspended because a bill was not paid.
	MissedPayment bool `json:"suspended_for_missed_payment"`
}

// Missed-payment outcomes, as dunning reports them.
const (
	MissedSuspended = "suspended"
	MissedRestored  = "restored"
	MissedCancelled = "cancelled"

	// MissedReasonPrefix starts the status reason of a plan suspended for a
	// missed payment; the invoice id follows. Only such a plan is resumed when
	// that bill is paid: a plan staff suspended for another reason stays so.
	MissedReasonPrefix = "missed payment of invoice "
)
