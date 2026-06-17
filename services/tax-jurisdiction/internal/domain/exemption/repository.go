package exemption

import "context"

// ExemptionRepository defines persistence for tax exemption certificates.
type ExemptionRepository interface {
	Create(ctx context.Context, e *Exemption) error
	GetByID(ctx context.Context, tenantID, id string) (*Exemption, error)
	Update(ctx context.Context, e *Exemption) error
	ListByTenant(ctx context.Context, tenantID, customerID, status string, limit int, cursor string) ([]Exemption, error)
	// FindActiveFor returns the first ACTIVE exemption matching the customer +
	// jurisdiction (+ category, where category-specific certs take precedence).
	FindActiveFor(ctx context.Context, tenantID, customerID, jurisdictionCode, taxCategory string) (*Exemption, error)
}
