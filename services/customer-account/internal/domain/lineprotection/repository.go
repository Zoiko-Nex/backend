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
	// CountFailures counts refused port-out credential checks for a number
	// since a time.
	CountFailures(ctx context.Context, tenantID, msisdn string, since time.Time) (int, error)
	RecordRequest(ctx context.Context, r *RequestRecord) error
	ListOpenRequests(ctx context.Context, tenantID string, limit int) ([]RequestRecord, error)
	GetRequest(ctx context.Context, tenantID, requestID string) (*RequestRecord, error)
	ResolveRequest(ctx context.Context, r *RequestRecord) error
	// RecordConfirmation stores r's latest SIM-change recheck.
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

	// AlertEmail returns the verified email of the customer holding an active
	// protected line, primary first, or "" when there is none (or the customer
	// was erased).
	AlertEmail(ctx context.Context, tenantID, msisdn string) (string, error)

	// SetEvidenceID stores the Evidence Ledger id of the latest change on a
	// ProtectionRequest, LineProtection or ProtectionMeasure row.
	SetEvidenceID(ctx context.Context, aggregateType, tenantID, aggregateID, evidenceID string) error
}
