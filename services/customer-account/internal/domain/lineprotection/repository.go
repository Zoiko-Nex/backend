package lineprotection

import (
	"context"
	"time"
)

// Repository stores line protections and protected requests. Every method is
// tenant-scoped.
type Repository interface {
	// ActiveLine returns the active protection for a number with its
	// account's facts, or nil when there is none.
	ActiveLine(ctx context.Context, tenantID, msisdn string) (*Line, error)
	// AccountLocked reports whether an open, complete line separation request
	// locks the account (Separation.AccountLocked, for the account itself).
	AccountLocked(ctx context.Context, tenantID, accountID string) (bool, error)
	// AnyAccountLocked reports whether the tenant has any such request open.
	AnyAccountLocked(ctx context.Context, tenantID string) (bool, error)
	// CountFailures counts refused port-out credential checks for a number
	// since a time.
	CountFailures(ctx context.Context, tenantID, msisdn string, since time.Time) (int, error)
	RecordRequest(ctx context.Context, r *RequestRecord) error
	ListOpenRequests(ctx context.Context, tenantID string, limit int) ([]RequestRecord, error)
	GetRequest(ctx context.Context, tenantID, requestID string) (*RequestRecord, error)
	ResolveRequest(ctx context.Context, r *RequestRecord) error
	// RecordConfirmation stores r's latest recheck.
	RecordConfirmation(ctx context.Context, r *RequestRecord) error
	// SummariseRequests counts requests of one type recorded in [from, to).
	SummariseRequests(ctx context.Context, tenantID, requestType string, from, to time.Time) (*RequestSummary, error)

	CreateMeasure(ctx context.Context, m *Measure) error
	GetMeasure(ctx context.Context, tenantID, measureID string) (*Measure, error)
	// ListMeasures lists the measures in effect at any time in [from, to);
	// zero times list them all.
	ListMeasures(ctx context.Context, tenantID string, from, to time.Time) ([]Measure, error)
	// RetireMeasure records m's retirement when the stored version still
	// equals m.Version. ErrVersionConflict otherwise.
	RetireMeasure(ctx context.Context, m *Measure) error

	CreateProtection(ctx context.Context, p *Protection) error
	GetProtection(ctx context.Context, tenantID, protectionID string) (*Protection, error)
	ListProtectionsByAccount(ctx context.Context, tenantID, accountID string) ([]Protection, error)
	// UpdateProtection writes PIN and both locks when the stored version still
	// equals p.Version, and bumps it. ErrVersionConflict otherwise.
	UpdateProtection(ctx context.Context, p *Protection) error
	// MoveNumber gives the customer's active protection of oldMSISDN the number
	// msisdn, and returns it. nil when the customer has none under the old number.
	MoveNumber(ctx context.Context, tenantID, customerID, oldMSISDN, msisdn, actor string) (*Protection, error)

	// AlertEmailToken returns the vault token of the verified email of the
	// customer holding an active protected line, or "" when there is none (or
	// the customer was erased). For 30 days after an email is replaced it is the
	// earlier one, so whoever changed it cannot intercept the alert.
	AlertEmailToken(ctx context.Context, tenantID, msisdn string) (string, error)

	// CreateAlertHold stores an active hold. ErrHoldExists when the line
	// already has one.
	CreateAlertHold(ctx context.Context, h *AlertHold) error
	GetAlertHold(ctx context.Context, tenantID, holdID string) (*AlertHold, error)
	ListAlertHolds(ctx context.Context, tenantID, protectionID string) ([]AlertHold, error)
	// ReleaseAlertHold records the release when the stored version still
	// equals h.Version. ErrVersionConflict otherwise.
	ReleaseAlertHold(ctx context.Context, h *AlertHold) error
	// AlertWithheld reports whether any protected line with this number has an
	// active alert hold.
	AlertWithheld(ctx context.Context, tenantID, msisdn string) (bool, error)

	// SetEvidenceID stores the Evidence Ledger id of the latest change on a
	// ProtectionRequest, LineProtection, ProtectionMeasure or LineAlertHold row.
	SetEvidenceID(ctx context.Context, aggregateType, tenantID, aggregateID, evidenceID string) error
}
