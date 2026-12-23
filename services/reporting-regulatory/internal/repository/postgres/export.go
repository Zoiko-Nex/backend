package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/reporting-regulatory/internal/domain/export"
)

type ExportRepository struct {
	pool *pgxpool.Pool
}

func NewExportRepository(pool *pgxpool.Pool) *ExportRepository {
	return &ExportRepository{pool: pool}
}

const exportColumns = `
	export_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
	export_type, report_period, status, storage_ref, signing_key_id, signature,
	evidence_id, policy_version_id, source_ids, submitted_at, correlation_id,
	created_at, updated_at, version, submitted_by, filing_reference`

func scanExport(row pgx.Row) (*export.RegulatoryExport, error) {
	e := &export.RegulatoryExport{}
	var storageRef, signingKeyID, signature, evidenceID, policyVersionID, correlationID, submittedBy, filingReference *string
	err := row.Scan(
		&e.ExportID, &e.TenantID, &e.BrandID, &e.DataResidencyRegion, &e.JurisdictionCode,
		&e.ExportType, &e.ReportPeriod, &e.Status,
		&storageRef, &signingKeyID, &signature, &evidenceID, &policyVersionID,
		&e.SourceIDs, &e.SubmittedAt, &correlationID,
		&e.CreatedAt, &e.UpdatedAt, &e.Version, &submittedBy, &filingReference,
	)
	if err != nil {
		return nil, err
	}
	if storageRef != nil {
		e.StorageRef = *storageRef
	}
	if signingKeyID != nil {
		e.SigningKeyID = *signingKeyID
	}
	if signature != nil {
		e.Signature = *signature
	}
	if evidenceID != nil {
		e.EvidenceID = *evidenceID
	}
	if policyVersionID != nil {
		e.PolicyVersionID = *policyVersionID
	}
	if correlationID != nil {
		e.CorrelationID = *correlationID
	}
	if submittedBy != nil {
		e.SubmittedBy = *submittedBy
	}
	if filingReference != nil {
		e.FilingReference = *filingReference
	}
	return e, nil
}

// Create inserts an export. A token with no brand is a tenant-level caller,
// stored as the all-zero brand the column defaults to (an empty string is not
// a UUID and failed every such insert).
func (r *ExportRepository) Create(ctx context.Context, e *export.RegulatoryExport) error {
	qr := GetQueryer(ctx, r.pool)
	_, err := qr.Exec(ctx, `
		INSERT INTO reporting.regulatory_exports (
			export_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			export_type, report_period, status, source_ids, correlation_id, created_at, updated_at, version
		) VALUES ($1,$2,COALESCE(NULLIF($3,'')::uuid,'00000000-0000-0000-0000-000000000000'),$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		e.ExportID, e.TenantID, e.BrandID, e.DataResidencyRegion, e.JurisdictionCode,
		e.ExportType, e.ReportPeriod, e.Status, e.SourceIDs, e.CorrelationID,
		e.CreatedAt, e.UpdatedAt, e.Version,
	)
	return err
}

func (r *ExportRepository) GetByID(ctx context.Context, tenantID, exportID string) (*export.RegulatoryExport, error) {
	row := r.pool.QueryRow(ctx,
		`SELECT `+exportColumns+` FROM reporting.regulatory_exports WHERE tenant_id=$1::uuid AND export_id=$2::uuid`,
		tenantID, exportID,
	)
	e, err := scanExport(row)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("export not found: %s", exportID)
	}
	return e, err
}

func (r *ExportRepository) List(ctx context.Context, tenantID, exportType, status, region string, limit, offset int) ([]*export.RegulatoryExport, error) {
	query := `SELECT ` + exportColumns + ` FROM reporting.regulatory_exports WHERE tenant_id=$1::uuid`
	args := []any{tenantID}
	i := 2
	if exportType != "" {
		query += fmt.Sprintf(" AND export_type=$%d", i)
		args = append(args, exportType)
		i++
	}
	if status != "" {
		query += fmt.Sprintf(" AND status=$%d", i)
		args = append(args, status)
		i++
	}
	// ADR-007: filter by data_residency_region when supplied to prevent cross-region data leakage
	if region != "" {
		query += fmt.Sprintf(" AND data_residency_region=$%d", i)
		args = append(args, region)
		i++
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d OFFSET $%d", i, i+1)
	args = append(args, limit, offset)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*export.RegulatoryExport
	for rows.Next() {
		e, err := scanExport(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, e)
	}
	return results, rows.Err()
}

func (r *ExportRepository) Update(ctx context.Context, e *export.RegulatoryExport) error {
	qr := GetQueryer(ctx, r.pool)
	tag, err := qr.Exec(ctx, `
		UPDATE reporting.regulatory_exports SET
			status=$1, storage_ref=$2, signing_key_id=$3, signature=$4,
			evidence_id=$5, policy_version_id=$6, submitted_at=$7,
			updated_at=$8, version=version+1,
			submitted_by=NULLIF($12, ''), filing_reference=NULLIF($13, '')
		WHERE export_id=$9::uuid AND tenant_id=$10::uuid AND version=$11`,
		e.Status, e.StorageRef, e.SigningKeyID, e.Signature,
		e.EvidenceID, e.PolicyVersionID, e.SubmittedAt,
		e.UpdatedAt, e.ExportID, e.TenantID, e.Version-1,
		e.SubmittedBy, e.FilingReference,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("optimistic concurrency conflict on export %s", e.ExportID)
	}
	return nil
}
