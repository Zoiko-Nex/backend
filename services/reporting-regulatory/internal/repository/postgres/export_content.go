package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/reporting-regulatory/internal/domain/export"
)

// ExportContentRepository stores generated export contents (migration 000005).
type ExportContentRepository struct {
	pool *pgxpool.Pool
}

func NewExportContentRepository(pool *pgxpool.Pool) *ExportContentRepository {
	return &ExportContentRepository{pool: pool}
}

var _ export.ContentRepository = (*ExportContentRepository)(nil)

func (r *ExportContentRepository) SaveContent(ctx context.Context, c *export.Content) error {
	db := GetQueryer(ctx, r.pool)
	_, err := db.Exec(ctx, `INSERT INTO reporting.export_contents
		(export_id, tenant_id, brand_id, content_type, content, content_sha256, created_by, updated_by,
		 correlation_id, source_system)
		VALUES ($1::uuid, $2::uuid, NULLIF($3,'')::uuid, $4, $5, $6, NULLIF($7,''), NULLIF($7,''),
		        NULLIF($8,''), 'reporting-regulatory')`,
		c.ExportID, c.TenantID, c.BrandID, c.ContentType, string(c.Content), c.ContentSHA256, c.CreatedBy, c.CorrelationID)
	if err != nil {
		return fmt.Errorf("save export content: %w", err)
	}
	return nil
}

// GetContent returns the stored bytes exactly as written (a TEXT column, not
// JSONB, which would reorder keys), so content_sha256 still matches them.
func (r *ExportContentRepository) GetContent(ctx context.Context, tenantID, exportID string) (*export.Content, error) {
	db := GetQueryer(ctx, r.pool)
	var c export.Content
	var content string
	err := db.QueryRow(ctx, `SELECT export_id::text, tenant_id::text, COALESCE(brand_id::text,''), content_type,
		       content, content_sha256, COALESCE(created_by,''), COALESCE(correlation_id,'')
		FROM reporting.export_contents
		WHERE export_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`, exportID, tenantID).Scan(
		&c.ExportID, &c.TenantID, &c.BrandID, &c.ContentType, &content, &c.ContentSHA256, &c.CreatedBy, &c.CorrelationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get export content: %w", err)
	}
	c.Content = []byte(content)
	return &c, nil
}
