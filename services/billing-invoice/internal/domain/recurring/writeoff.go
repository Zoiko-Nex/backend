package recurring

import (
	"errors"
	"slices"
	"time"
)

// Who approves a write-off by a tenant's own staff.
const (
	SingleAuthorized = "SINGLE_AUTHORIZED" // the person who asks
	DualControl      = "DUAL_CONTROL"      // someone else

	// BySuperAdmin marks one the platform's super admin made, as the tenant allows.
	BySuperAdmin = "SUPER_ADMIN"
)

var (
	ErrWriteOffsOff      = errors.New("no write-off is possible until this tenant has chosen who approves one")
	ErrSuperAdminBarred  = errors.New("this tenant does not allow the platform's super admin to write off its bills")
	ErrPeriodClosed      = errors.New("this month of the books is closed")
	ErrTenantOwnDecision = errors.New("only the tenant's own admin can change this")
)

// Write-off states. Only POSTED changes what the bill owes.
const (
	WriteOffPending  = "PENDING"
	WriteOffPosted   = "POSTED"
	WriteOffRejected = "REJECTED"
)

// WriteOff is an accounting entry: it is not a refund and does not itself
// release the customer from the debt.
type WriteOff struct {
	ID            string `json:"write_off_id"`
	TenantID      string `json:"-"`
	BrandID       string `json:"brand_id"`
	Region        string `json:"-"`
	InvoiceID     string `json:"invoice_id"`
	InvoiceNumber string `json:"invoice_number"`
	Reference     string `json:"-"`
	Amount        int64  `json:"amount_minor_units"`
	CurrencyCode  string `json:"currency_code"`
	Reason        string `json:"reason"`
	// AccountingDate is the day it belongs to in the books, YYYY-MM-DD.
	AccountingDate string `json:"accounting_date"`
	// Corrects is the posted write-off this one undoes, in full.
	Corrects     string     `json:"corrects_write_off_id,omitempty"`
	Status       string     `json:"status"`
	ApprovalMode string     `json:"approval_mode"`
	RequestedBy  string     `json:"requested_by"`
	DecidedBy    string     `json:"decided_by,omitempty"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	DecisionNote string     `json:"decision_note,omitempty"`
	EvidenceID   string     `json:"evidence_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// WriteOffFilter narrows the history. From and To are accounting dates, both
// included. An empty field does not filter.
type WriteOffFilter struct {
	InvoiceID, Status, From, To string
	Limit, Offset               int
}

func (f WriteOffFilter) Validate() error {
	for _, d := range []string{f.From, f.To} {
		if d != "" && !isDate(d) {
			return Invalid("from and to must be dates such as 2027-01-31")
		}
	}
	return nil
}

// WriteOffSettings is the tenant's own choice of who may write off its bills. An
// empty ApprovalMode is a tenant that has not chosen: nobody may.
type WriteOffSettings struct {
	TenantID          string     `json:"-"`
	ApprovalMode      string     `json:"approval_mode"`
	SuperAdminAllowed bool       `json:"super_admin_allowed"`
	SuperAdminUntil   *time.Time `json:"super_admin_until,omitempty"` // nil is until the tenant takes it back
	UpdatedBy         string     `json:"updated_by"`
	Reason            string     `json:"reason"`
}

func (s *WriteOffSettings) Validate(now time.Time) error {
	switch {
	case !slices.Contains([]string{SingleAuthorized, DualControl}, s.ApprovalMode):
		return Invalid("approval_mode must be SINGLE_AUTHORIZED or DUAL_CONTROL")
	case s.SuperAdminUntil != nil && !s.SuperAdminAllowed:
		return Invalid("super_admin_until belongs to super_admin_allowed: true")
	case s.SuperAdminUntil != nil && !s.SuperAdminUntil.After(now):
		return Invalid("super_admin_until must be later than now")
	}
	return nil
}

// ModeFor answers the rule a new write-off is made under, or why there is none.
func (s *WriteOffSettings) ModeFor(superAdmin bool, now time.Time) (string, error) {
	switch {
	case s.ApprovalMode == "":
		return "", ErrWriteOffsOff
	case !superAdmin:
		return s.ApprovalMode, nil
	case !s.SuperAdminAllowed || (s.SuperAdminUntil != nil && !now.Before(*s.SuperAdminUntil)):
		return "", ErrSuperAdminBarred
	}
	return BySuperAdmin, nil
}
