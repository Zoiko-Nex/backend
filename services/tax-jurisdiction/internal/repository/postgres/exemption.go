package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/tax-jurisdiction/internal/domain/exemption"
)

type exemptionRepository struct {
	pool *pgxpool.Pool
}

func NewExemptionRepository(pool *pgxpool.Pool) exemption.ExemptionRepository {
	return &exemptionRepository{pool: pool}
}

func (r *exemptionRepository) Create(ctx context.Context, e *exemption.Exemption) error {
	db := GetQueryer(ctx, r.pool)

	now := time.Now().UTC()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	if e.UpdatedAt.IsZero() {
		e.UpdatedAt = now
	}
	if e.ValidFrom.IsZero() {
		e.ValidFrom = now
	}
	if e.Version == 0 {
		e.Version = 1
	}
	if e.DataResidencyRegion == "" {
		e.DataResidencyRegion = "us-east-1"
	}

	query := `
		INSERT INTO tax.exemptions (
			exemption_id, tenant_id, brand_id, data_residency_region,
			customer_id, jurisdiction_code, tax_category,
			certificate_ref, exemption_reason, status,
			valid_from, valid_to, evidence_id, correlation_id,
			version, created_at, created_by, updated_at, updated_by
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5::uuid, $6, $7,
			$8, $9, $10,
			$11, $12, $13, $14,
			$15, $16, $17, $18, $19
		)
		RETURNING exemption_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		e.ID, e.TenantID, e.BrandID, e.DataResidencyRegion,
		e.CustomerID, e.JurisdictionCode, nullableText(e.TaxCategory),
		e.CertificateRef, nullableText(e.ExemptionReason), e.Status,
		e.ValidFrom, e.ValidTo, nullableText(e.EvidenceID), nullableText(e.CorrelationID),
		e.Version, e.CreatedAt, nullableText(e.CreatedBy), e.UpdatedAt, nullableText(e.UpdatedBy),
	).Scan(&e.ID, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to create exemption: %w", err)
	}
	return nil
}

func (r *exemptionRepository) GetByID(ctx context.Context, tenantID, id string) (*exemption.Exemption, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectExemptionColumns + ` WHERE exemption_id = $1::uuid AND tenant_id = $2::uuid AND deleted_at IS NULL`
	e, err := scanExemption(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

func (r *exemptionRepository) Update(ctx context.Context, e *exemption.Exemption) error {
	db := GetQueryer(ctx, r.pool)
	currentVersion := e.Version
	newVersion := currentVersion + 1
	e.UpdatedAt = time.Now().UTC()

	query := `
		UPDATE tax.exemptions
		SET status = $1, exemption_reason = $2, valid_to = $3,
		    version = $4, updated_at = $5, updated_by = $6
		WHERE exemption_id = $7::uuid AND tenant_id = $8::uuid AND version = $9 AND deleted_at IS NULL
	`
	cmd, err := db.Exec(ctx, query,
		e.Status, nullableText(e.ExemptionReason), e.ValidTo,
		newVersion, e.UpdatedAt, nullableText(e.UpdatedBy),
		e.ID, e.TenantID, currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update exemption: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}
	e.Version = newVersion
	return nil
}

func (r *exemptionRepository) ListByTenant(ctx context.Context, tenantID, customerID, status string, limit int, cursor string) ([]exemption.Exemption, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	query := selectExemptionColumns + ` WHERE tenant_id = $1::uuid AND deleted_at IS NULL`
	args := []any{tenantID}
	argIdx := 2

	if customerID != "" {
		query += fmt.Sprintf(" AND customer_id = $%d::uuid", argIdx)
		args = append(args, customerID)
		argIdx++
	}
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", argIdx)
		args = append(args, status)
		argIdx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND exemption_id > $%d::uuid", argIdx)
		args = append(args, cursor)
		argIdx++
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", argIdx)
	args = append(args, limit)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanExemptions(rows)
}

func (r *exemptionRepository) FindActiveFor(ctx context.Context, tenantID, customerID, jurisdictionCode, taxCategory string) (*exemption.Exemption, error) {
	db := GetQueryer(ctx, r.pool)
	// Category-specific certificate takes precedence over an all-category one.
	query := selectExemptionColumns + `
		WHERE tenant_id = $1::uuid AND customer_id = $2::uuid AND jurisdiction_code = $3
		  AND status = 'ACTIVE' AND deleted_at IS NULL
		  AND (tax_category IS NULL OR tax_category = $4)
		  AND valid_from <= NOW()
		  AND (valid_to IS NULL OR valid_to >= NOW())
		ORDER BY tax_category NULLS LAST
		LIMIT 1`
	e, err := scanExemption(db.QueryRow(ctx, query, tenantID, customerID, jurisdictionCode, taxCategory))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

// ─── Scan helpers ─────────────────────────────────────────────────────────

const selectExemptionColumns = `
	SELECT exemption_id, tenant_id, brand_id, data_residency_region,
	       customer_id, jurisdiction_code, tax_category,
	       certificate_ref, exemption_reason, status,
	       valid_from, valid_to, evidence_id, correlation_id,
	       version, created_at, created_by, updated_at, updated_by, deleted_at, deleted_by
	FROM tax.exemptions`

func scanExemptions(rows pgx.Rows) ([]exemption.Exemption, error) {
	var out []exemption.Exemption
	for rows.Next() {
		e, err := scanExemption(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func scanExemption(row rowScanner) (*exemption.Exemption, error) {
	var e exemption.Exemption
	var taxCategory, exemptionReason, evidenceID, correlationID *string
	var createdBy, updatedBy, deletedBy *string

	err := row.Scan(
		&e.ID, &e.TenantID, &e.BrandID, &e.DataResidencyRegion,
		&e.CustomerID, &e.JurisdictionCode, &taxCategory,
		&e.CertificateRef, &exemptionReason, &e.Status,
		&e.ValidFrom, &e.ValidTo, &evidenceID, &correlationID,
		&e.Version, &e.CreatedAt, &createdBy, &e.UpdatedAt, &updatedBy, &e.DeletedAt, &deletedBy,
	)
	if err != nil {
		return nil, err
	}
	e.TaxCategory = derefString(taxCategory)
	e.ExemptionReason = derefString(exemptionReason)
	e.EvidenceID = derefString(evidenceID)
	e.CorrelationID = derefString(correlationID)
	e.CreatedBy = derefString(createdBy)
	e.UpdatedBy = derefString(updatedBy)
	e.DeletedBy = derefString(deletedBy)
	return &e, nil
}
