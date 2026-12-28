package recurring

import (
	"context"
	"time"
)

// Repository stores monthly billing. Every method is scoped to a tenant, except
// EnabledSettings, which the scheduler uses to find the brands to bill.
type Repository interface {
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
	SetPaymentStatus(ctx context.Context, tenantID, invoiceID, status string) error
	// WriteOffSettings answers ErrNotFound until the tenant has chosen.
	WriteOffSettings(ctx context.Context, tenantID string) (*WriteOffSettings, error)
	SaveWriteOffSettings(ctx context.Context, s *WriteOffSettings) error
	// AddWriteOff stores a waiting write-off; one bill has at most one.
	AddWriteOff(ctx context.Context, w *WriteOff) error
	LockWriteOff(ctx context.Context, tenantID, id string) (*WriteOff, error)
	DecideWriteOff(ctx context.Context, w *WriteOff) error
	ListWriteOffs(ctx context.Context, tenantID, invoiceID, status string, limit, offset int) ([]WriteOff, error)
	// UnpaidBills lists up to limit issued bills for plans that still owe money,
	// by invoice id after the given one. invoiceID narrows it to one bill.
	UnpaidBills(ctx context.Context, tenantID, brandID, invoiceID, after string, limit int) ([]UnpaidBill, error)
}
