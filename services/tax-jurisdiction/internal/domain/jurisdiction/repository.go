package jurisdiction

import "context"

// JurisdictionPolicyRepository defines persistence for JurisdictionPolicy.
type JurisdictionPolicyRepository interface {
	Create(ctx context.Context, policy *JurisdictionPolicy) error
	GetByID(ctx context.Context, tenantID, id string) (*JurisdictionPolicy, error)
	Update(ctx context.Context, policy *JurisdictionPolicy) error
	// GetActiveByJurisdiction resolves the single ACTIVE policy for a jurisdiction.
	GetActiveByJurisdiction(ctx context.Context, tenantID, jurisdictionCode string) (*JurisdictionPolicy, error)
	ListByTenant(ctx context.Context, tenantID, jurisdictionCode, status string, limit int, cursor string) ([]JurisdictionPolicy, string, error)
}
