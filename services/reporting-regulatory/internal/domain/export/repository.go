package export

import "context"

type Repository interface {
	Create(ctx context.Context, e *RegulatoryExport) error
	GetByID(ctx context.Context, tenantID, exportID string) (*RegulatoryExport, error)
	// List supports optional filtering by exportType, status, and region (ADR-007).
	List(ctx context.Context, tenantID, exportType, status, region string, limit, offset int) ([]*RegulatoryExport, error)
	Update(ctx context.Context, e *RegulatoryExport) error
}

// Content is the stored content of a generated export: the exact bytes and
// their SHA-256.
type Content struct {
	ExportID      string
	TenantID      string
	BrandID       string
	ContentType   string
	Content       []byte
	ContentSHA256 string
	CreatedBy     string
	CorrelationID string
}

// ContentRepository stores export contents. Content is written once and never
// changed.
type ContentRepository interface {
	SaveContent(ctx context.Context, c *Content) error
	GetContent(ctx context.Context, tenantID, exportID string) (*Content, error)
}
