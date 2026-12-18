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

	CreateProtection(ctx context.Context, p *Protection) error
	GetProtection(ctx context.Context, tenantID, protectionID string) (*Protection, error)
	ListProtectionsByAccount(ctx context.Context, tenantID, accountID string) ([]Protection, error)
	// UpdateProtection writes PIN and both locks when the stored version still
	// equals p.Version, and bumps it. ErrVersionConflict otherwise.
	UpdateProtection(ctx context.Context, p *Protection) error
}
