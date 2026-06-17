package suspense

import "context"

type Repository interface {
	Create(ctx context.Context, s *SuspenseEntry) error
	GetByID(ctx context.Context, tenantID, id string) (*SuspenseEntry, error)
	Update(ctx context.Context, s *SuspenseEntry) error
	List(ctx context.Context, tenantID, status string, limit, offset int) ([]SuspenseEntry, error)
	GetByRawRecordID(ctx context.Context, tenantID, rawRecordID string) (*SuspenseEntry, error)
}
