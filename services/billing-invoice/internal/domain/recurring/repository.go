package recurring

import (
	"context"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

// Repository stores monthly billing. Every method is scoped to a tenant, except
// EnabledSettings, which the scheduler uses to find the brands to bill.
type Repository interface {
	// Figures sums a brand's months from start up to end, and how it stands on today.
	Figures(ctx context.Context, tenantID, brandID string, start, end, today time.Time) (*Figures, error)
	// BillHolders answers the ids of the customers of the bill with this number.
	BillHolders(ctx context.Context, tenantID, number string) ([]string, error)
	// CustomerBills and CustomerPlans are the customer's, newest first, limit at most.
	CustomerBills(ctx context.Context, tenantID, customerID string, limit int) ([]CustomerBill, error)
	CustomerPlans(ctx context.Context, tenantID, customerID string, limit int) ([]Subscription, error)

	// LineActionSeen reports whether a line change is recorded already, and
	// whether a later one of the same sort is. SaveLineAction records it.
	LineActionSeen(ctx context.Context, a LineAction) (known, overtaken bool, err error)
	SaveLineAction(ctx context.Context, a LineAction, region, jurisdiction string, applied bool) error

	// LockLine lets one transaction at a time work on a line, and answers
	// whether ordering says it is internal.
	LockLine(ctx context.Context, tenantID, line string) (internal bool, err error)
	// SaveInternalLine answers false when a later word is recorded already.
	SaveInternalLine(ctx context.Context, l InternalLine) (bool, error)
	// LivePlanOfLine locks the line's running plan, nil when it has none, and
	// answers whether it was ever billed.
	LivePlanOfLine(ctx context.Context, tenantID, line string) (*Subscription, bool, error)
	HeldPlans(ctx context.Context, tenantID, brandID string) ([]Subscription, error)

	SaveSettings(ctx context.Context, s *Settings) error
	GetSettings(ctx context.Context, tenantID, brandID string) (*Settings, error)
	EnabledSettings(ctx context.Context) ([]Settings, error)

	CreateSubscription(ctx context.Context, s *Subscription) error
	GetSubscription(ctx context.Context, tenantID, id string) (*Subscription, error)
	GetSubscriptionForUpdate(ctx context.Context, tenantID, id string) (*Subscription, error)
	ListSubscriptions(ctx context.Context, tenantID, accountID string, limit, offset int) ([]Subscription, error)
	// UpdateSubscription fails with ErrVersionConflict when it changed meanwhile.
	UpdateSubscription(ctx context.Context, s *Subscription) error
	// DuePeriods lists the months up to and including upTo with an unbilled plan.
	// A plan on hold is never due.
	DuePeriods(ctx context.Context, tenantID, brandID string, upTo time.Time) ([]time.Time, error)
	DueSubscriptions(ctx context.Context, tenantID, brandID string, period time.Time) ([]Subscription, error)

	CreatePromotion(ctx context.Context, p *Promotion) error
	GetPromotion(ctx context.Context, tenantID, id string) (*Promotion, error)
	ListPromotions(ctx context.Context, tenantID string) ([]Promotion, error)
	SetPromotionStatus(ctx context.Context, p *Promotion, from string) error
	Enrol(ctx context.Context, tenantID, promotionID, subscriptionID, actor string) error
	Enrolments(ctx context.Context, tenantID, subscriptionID string) ([]Enrolment, error)
	EndEnrolment(ctx context.Context, tenantID, enrolmentID, status, reason string) error
	AddCycle(ctx context.Context, tenantID, enrolmentID, invoiceID string, discount int64) error
	// CountCycles counts the invoice's discount cycles as paid, once, and closes
	// an enrolment whose cycles are used up.
	CountCycles(ctx context.Context, tenantID, invoiceID string) error

	// LockRun runs fn while no other process works on the brand's runs. It
	// answers ErrConflict when another one does.
	LockRun(ctx context.Context, tenantID, brandID string, fn func(ctx context.Context) error) error
	// EnsureRun starts the month's run, or reopens it: it is called only when
	// something is due, such as an account that failed the month before.
	EnsureRun(ctx context.Context, tenantID, brandID string, period time.Time, actor string) (*Run, error)
	GetRun(ctx context.Context, tenantID, id string) (*Run, error)
	ListRuns(ctx context.Context, tenantID, brandID string) ([]Run, error)
	OpenRuns(ctx context.Context, tenantID, brandID string) ([]Run, error)
	SetRunStatus(ctx context.Context, tenantID, id, status string) error
	// ApproveRun records who approved the invoices prepared so far. An empty
	// approver clears it, when invoices were added after the approval.
	ApproveRun(ctx context.Context, tenantID, id, approver string) error
	ClearRunErrors(ctx context.Context, tenantID, runID string) error
	SaveRunItem(ctx context.Context, tenantID, runID string, it RunItem) error
	MarkBilled(ctx context.Context, tenantID, subscriptionID, invoiceID string, period time.Time) error
	NextInvoiceNumber(ctx context.Context, tenantID string, period time.Time) (string, error)

	// AddReceipt answers false when this reference is already recorded.
	AddReceipt(ctx context.Context, r *Receipt) (bool, error)
	// LockBalance locks the invoice and answers its balance.
	LockBalance(ctx context.Context, tenantID, invoiceID string) (Balance, error)
	// Balance is LockBalance without the lock, for showing.
	Balance(ctx context.Context, tenantID, invoiceID string) (Balance, error)
	SetPaymentStatus(ctx context.Context, tenantID, invoiceID, status string) error
	// WriteOffSettings answers ErrNotFound until the tenant has chosen.
	WriteOffSettings(ctx context.Context, tenantID string) (*WriteOffSettings, error)
	SaveWriteOffSettings(ctx context.Context, s *WriteOffSettings) error
	// AddWriteOff stores a waiting write-off; one bill has at most one.
	AddWriteOff(ctx context.Context, w *WriteOff) error
	LockWriteOff(ctx context.Context, tenantID, id string) (*WriteOff, error)
	DecideWriteOff(ctx context.Context, w *WriteOff) error
	ListWriteOffs(ctx context.Context, tenantID string, f WriteOffFilter) ([]WriteOff, error)
	AddFeeRule(ctx context.Context, r *FeeRule) error
	// FeeRules lists a brand's rules, newest first.
	FeeRules(ctx context.Context, tenantID, brandID string) ([]FeeRule, error)
	LockFeeRule(ctx context.Context, tenantID, id string) (*FeeRule, error)
	SetFeeRuleStatus(ctx context.Context, r *FeeRule, from string) error
	// AddFeeCharge answers false, and the recorded one, when this event was
	// already charged.
	AddFeeCharge(ctx context.Context, c *FeeCharge) (bool, error)
	FeeChargeFor(ctx context.Context, tenantID, feeType, eventReference string) (*FeeCharge, error)
	// PendingFees lists what waits for the account's next bill. A fee whose rule
	// has been suspended or retired waits with it.
	PendingFees(ctx context.Context, tenantID, brandID, accountID, currency string) ([]FeeCharge, error)
	BillFee(ctx context.Context, c *FeeCharge, invoiceID string) error
	WaiveFee(ctx context.Context, tenantID, id, reason, actor string) (*FeeCharge, error)
	FeeCharges(ctx context.Context, tenantID, accountID, invoiceID, status string, limit, offset int) ([]FeeCharge, error)
	// AddReversal answers false when this report is already recorded, or the
	// payment is already in an open one.
	AddReversal(ctx context.Context, v *Reversal) (bool, error)
	GetReversal(ctx context.Context, tenantID, id string) (*Reversal, error)
	LockReversal(ctx context.Context, tenantID, id string) (*Reversal, error)
	DecideReversal(ctx context.Context, v *Reversal) error
	ListReversals(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]Reversal, error)
	AddBillDetails(ctx context.Context, d *BillDetails) error
	// BillDetails lists a brand's versions, newest first.
	BillDetails(ctx context.Context, tenantID, brandID string) ([]BillDetails, error)
	// BillPDF is the kept PDF of a bill, or nil.
	BillPDF(ctx context.Context, tenantID, invoiceID string) ([]byte, error)
	// KeepBillPDF keeps a bill's PDF. It answers false if one is kept already.
	KeepBillPDF(ctx context.Context, tenantID, region, invoiceID, detailsID, sum string, pdf []byte) (bool, error)
	NotePDF(ctx context.Context, tenantID, noteID string) ([]byte, error)
	KeepNotePDF(ctx context.Context, inv *billing.Invoice, n billing.Note, detailsID, sum string, pdf []byte) (bool, error)
	// BillsToEmail lists issued bills since a time whose email has not left, by
	// id after the one given.
	BillsToEmail(ctx context.Context, tenantID, brandID string, since time.Time, after string, limit int) ([]EmailDue, error)
	SaveBillEmail(ctx context.Context, tenantID, region, invoiceID, askedBy string, e BillEmail) error
	// CreditNotesToEmail and SaveCreditNoteEmail do the same for credit notes.
	CreditNotesToEmail(ctx context.Context, tenantID, brandID string, since time.Time, after string, limit int) ([]EmailDue, error)
	SaveCreditNoteEmail(ctx context.Context, tenantID, region, noteID, askedBy string, e BillEmail) error

	AddRefundPolicy(ctx context.Context, p *RefundPolicy) error
	// RefundPolicies lists a brand's versions, newest first.
	RefundPolicies(ctx context.Context, tenantID, brandID string) ([]RefundPolicy, error)
	WithdrawRefundPolicy(ctx context.Context, p *RefundPolicy) error
	// BillPayments lists the settled payments of a bill; Left excludes refunds
	// already made, approved or waiting.
	BillPayments(ctx context.Context, tenantID, invoiceID string) ([]BillPayment, error)
	// RefundTaken is what refunds already take from a plan on the bill, or from
	// the whole bill when subscriptionID is empty.
	RefundTaken(ctx context.Context, tenantID, invoiceID, subscriptionID string) (int64, error)
	AddRefund(ctx context.Context, r *BillRefund) error
	LockRefund(ctx context.Context, tenantID, id string) (*BillRefund, error)
	// UpdateRefund saves the decision and outcome of a refund that is still from.
	UpdateRefund(ctx context.Context, r *BillRefund, from string) error
	ListRefunds(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]BillRefund, error)
	// RestoreCycles gives back the discount months counted on a bill, once.
	RestoreCycles(ctx context.Context, tenantID, invoiceID, refundID, reversalID string) (int64, error)
	// UnpaidBills lists up to limit issued bills for plans that still owe money,
	// by invoice id after the given one. invoiceID narrows it to one bill.
	UnpaidBills(ctx context.Context, tenantID, brandID, invoiceID, after string, limit int) ([]UnpaidBill, error)
}
