package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/custmr-lfc-kyc/internal/domain/kyc"
)

type kycRepository struct {
	pool *pgxpool.Pool
}

func NewKYCRepository(pool *pgxpool.Pool) kyc.KYCRepository {
	return &kycRepository{pool: pool}
}

func (r *kycRepository) Create(ctx context.Context, c *kyc.KYCCase) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = now
	}
	query := `
		INSERT INTO kyc.cases (
			case_id, customer_id, tenant_id, brand_id,
			status, verification_level, risk_score, risk_level,
			provider_case_ref, provider_name,
			rejection_reason, compliance_notes, reviewed_by,
			reviewed_at, expires_at,
			correlation_id, trace_id, created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid,
			$5, $6, $7, $8,
			$9, $10,
			$11, $12, $13,
			$14, $15,
			$16, $17, $18, $19
		) RETURNING case_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		c.CaseID, c.CustomerID, c.TenantID, c.BrandID,
		c.Status, c.VerificationLevel, c.RiskScore, c.RiskLevel,
		c.ProviderCaseRef, c.ProviderName,
		c.RejectionReason, c.ComplianceNotes, c.ReviewedBy,
		c.ReviewedAt, c.ExpiresAt,
		c.CorrelationID, c.TraceID, c.CreatedAt, c.UpdatedAt,
	).Scan(&c.CaseID, &c.CreatedAt, &c.UpdatedAt)
}

func (r *kycRepository) GetByID(ctx context.Context, tenantID, caseID string) (*kyc.KYCCase, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT case_id, customer_id, tenant_id, brand_id,
		       status, verification_level, risk_score, risk_level,
		       COALESCE(provider_case_ref,''), COALESCE(provider_name,''),
		       COALESCE(rejection_reason,''), COALESCE(compliance_notes,''), COALESCE(reviewed_by,''),
		       reviewed_at, expires_at,
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       created_at, updated_at
		FROM kyc.cases
		WHERE case_id=$1::uuid AND tenant_id=$2::uuid
	`, caseID, tenantID))
}

func (r *kycRepository) GetByCustomerID(ctx context.Context, tenantID, customerID string) (*kyc.KYCCase, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT case_id, customer_id, tenant_id, brand_id,
		       status, verification_level, risk_score, risk_level,
		       COALESCE(provider_case_ref,''), COALESCE(provider_name,''),
		       COALESCE(rejection_reason,''), COALESCE(compliance_notes,''), COALESCE(reviewed_by,''),
		       reviewed_at, expires_at,
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       created_at, updated_at
		FROM kyc.cases
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY created_at DESC LIMIT 1
	`, customerID, tenantID))
}

func (r *kycRepository) scan(row pgx.Row) (*kyc.KYCCase, error) {
	var c kyc.KYCCase
	err := row.Scan(
		&c.CaseID, &c.CustomerID, &c.TenantID, &c.BrandID,
		&c.Status, &c.VerificationLevel, &c.RiskScore, &c.RiskLevel,
		&c.ProviderCaseRef, &c.ProviderName,
		&c.RejectionReason, &c.ComplianceNotes, &c.ReviewedBy,
		&c.ReviewedAt, &c.ExpiresAt,
		&c.CorrelationID, &c.TraceID,
		&c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("kyc case scan: %w", err)
	}
	return &c, nil
}

func (r *kycRepository) Update(ctx context.Context, c *kyc.KYCCase) error {
	db := GetQueryer(ctx, r.pool)
	c.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE kyc.cases
		SET status=$1, risk_score=$2, risk_level=$3,
		    provider_case_ref=$4, provider_name=$5,
		    rejection_reason=$6, compliance_notes=$7, reviewed_by=$8,
		    reviewed_at=$9, expires_at=$10, updated_at=$11
		WHERE case_id=$12::uuid AND tenant_id=$13::uuid
	`
	cmd, err := db.Exec(ctx, query,
		c.Status, c.RiskScore, c.RiskLevel,
		c.ProviderCaseRef, c.ProviderName,
		c.RejectionReason, c.ComplianceNotes, c.ReviewedBy,
		c.ReviewedAt, c.ExpiresAt, c.UpdatedAt,
		c.CaseID, c.TenantID,
	)
	if err != nil {
		return fmt.Errorf("kyc case update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return kyc.ErrCaseNotFound
	}
	return nil
}

func (r *kycRepository) List(ctx context.Context, tenantID string, limit, offset int) ([]*kyc.KYCCase, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT case_id, customer_id, tenant_id, brand_id,
		       status, verification_level, risk_score, risk_level,
		       COALESCE(provider_case_ref,''), COALESCE(provider_name,''),
		       COALESCE(rejection_reason,''), COALESCE(compliance_notes,''), COALESCE(reviewed_by,''),
		       reviewed_at, expires_at,
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       created_at, updated_at
		FROM kyc.cases
		WHERE tenant_id=$1::uuid
		ORDER BY created_at DESC LIMIT $2 OFFSET $3
	`
	rows, err := db.Query(ctx, query, tenantID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("kyc list: %w", err)
	}
	defer rows.Close()

	var cases []*kyc.KYCCase
	for rows.Next() {
		var c kyc.KYCCase
		if err := rows.Scan(
			&c.CaseID, &c.CustomerID, &c.TenantID, &c.BrandID,
			&c.Status, &c.VerificationLevel, &c.RiskScore, &c.RiskLevel,
			&c.ProviderCaseRef, &c.ProviderName,
			&c.RejectionReason, &c.ComplianceNotes, &c.ReviewedBy,
			&c.ReviewedAt, &c.ExpiresAt,
			&c.CorrelationID, &c.TraceID,
			&c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("kyc list scan: %w", err)
		}
		cases = append(cases, &c)
	}
	return cases, rows.Err()
}
