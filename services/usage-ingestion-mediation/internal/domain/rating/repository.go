package rating

import "context"

type Repository interface {
	Create(ctx context.Context, r *RatedRecord) error
	GetByID(ctx context.Context, tenantID, id string) (*RatedRecord, error)
	GetByNormalisedID(ctx context.Context, tenantID, normalisedID string) (*RatedRecord, error)
	List(ctx context.Context, tenantID, usageType string, isBillable *bool, limit, offset int) ([]RatedRecord, error)
}
