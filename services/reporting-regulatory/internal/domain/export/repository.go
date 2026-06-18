package export

import "context"

type Repository interface {
	Create(ctx context.Context, e *RegulatoryExport) error
	GetByID(ctx context.Context, tenantID, exportID string) (*RegulatoryExport, error)
	List(ctx context.Context, tenantID, exportType, status string, limit, offset int) ([]*RegulatoryExport, error)
	Update(ctx context.Context, e *RegulatoryExport) error
}
