package rawrecord

import "context"

type Repository interface {
	Create(ctx context.Context, r *RawRecord) error
	GetByID(ctx context.Context, tenantID, id string) (*RawRecord, error)
	Update(ctx context.Context, r *RawRecord) error
	List(ctx context.Context, tenantID, status string, limit, offset int) ([]RawRecord, error)
	IsDuplicate(ctx context.Context, tenantID, externalRecordID string) (bool, error)
	StoreDedupEntry(ctx context.Context, tenantID, externalRecordID, rawRecordID string) error
}
