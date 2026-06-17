package normalised

import "context"

type Repository interface {
	Create(ctx context.Context, r *NormalisedRecord) error
	GetByID(ctx context.Context, tenantID, id string) (*NormalisedRecord, error)
	Update(ctx context.Context, r *NormalisedRecord) error
	List(ctx context.Context, tenantID, status, usageType string, limit, offset int) ([]NormalisedRecord, error)
	GetByRawRecordID(ctx context.Context, tenantID, rawRecordID string) (*NormalisedRecord, error)
}
