package portout

import (
	"context"
	"time"
)

// Repository stores port-out protections and validations. Every method is
// tenant-scoped.
type Repository interface {
	// LineForValidation returns the active protection for a number with its
	// account's facts, or nil when there is none.
	LineForValidation(ctx context.Context, tenantID, msisdn string) (*Line, error)
	// CountFailures counts refused credential checks for a number since a time.
	CountFailures(ctx context.Context, tenantID, msisdn string, since time.Time) (int, error)
	RecordValidation(ctx context.Context, v *Validation) error
	ListOpenValidations(ctx context.Context, tenantID string, limit int) ([]Validation, error)
	GetValidation(ctx context.Context, tenantID, validationID string) (*Validation, error)
	ResolveValidation(ctx context.Context, v *Validation) error

	CreateProtection(ctx context.Context, p *Protection) error
	GetProtection(ctx context.Context, tenantID, protectionID string) (*Protection, error)
	ListProtectionsByAccount(ctx context.Context, tenantID, accountID string) ([]Protection, error)
	// UpdateProtection writes PIN and lock state when the stored version still
	// equals p.Version, and bumps it. ErrVersionConflict otherwise.
	UpdateProtection(ctx context.Context, p *Protection) error
}
