package export

import "context"

type Repository interface {
	Create(ctx context.Context, e *RegulatoryExport) error
	GetByID(ctx context.Context, tenantID, exportID string) (*RegulatoryExport, error)
	// List supports optional filtering by exportType, status, and region (ADR-007).
	List(ctx context.Context, tenantID, exportType, status, region string, limit, offset int) ([]*RegulatoryExport, error)
	Update(ctx context.Context, e *RegulatoryExport) error
}
