package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/custmr-lfc-kyc/internal/domain/document"
)

type documentRepository struct {
	pool *pgxpool.Pool
}

func NewDocumentRepository(pool *pgxpool.Pool) document.DocumentRepository {
	return &documentRepository{pool: pool}
}

func (r *documentRepository) Create(ctx context.Context, d *document.KYCDocument) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = now
	}
	query := `
		INSERT INTO kyc.documents (
			document_id, case_id, customer_id, tenant_id,
			document_type, document_number, issuing_country,
			issued_at, expires_at,
			storage_ref, mime_type, file_size_bytes,
			status, rejection_reason, verified_at,
			correlation_id, trace_id, created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4::uuid,
			$5, $6, $7,
			$8, $9,
			$10, $11, $12,
			$13, $14, $15,
			$16, $17, $18, $19
		) RETURNING document_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		d.DocumentID, d.CaseID, d.CustomerID, d.TenantID,
		d.DocumentType, d.DocumentNumber, d.IssuingCountry,
		d.IssuedAt, d.ExpiresAt,
		d.StorageRef, d.MimeType, d.FileSizeBytes,
		d.Status, d.RejectionReason, d.VerifiedAt,
		d.CorrelationID, d.TraceID, d.CreatedAt, d.UpdatedAt,
	).Scan(&d.DocumentID, &d.CreatedAt, &d.UpdatedAt)
}

func (r *documentRepository) GetByID(ctx context.Context, tenantID, documentID string) (*document.KYCDocument, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT document_id, case_id, customer_id, tenant_id,
		       document_type, COALESCE(document_number,''), COALESCE(issuing_country,''),
		       issued_at, expires_at,
		       storage_ref, COALESCE(mime_type,''), file_size_bytes,
		       status, COALESCE(rejection_reason,''), verified_at,
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       created_at, updated_at
		FROM kyc.documents
		WHERE document_id=$1::uuid AND tenant_id=$2::uuid
	`, documentID, tenantID))
}

func (r *documentRepository) scan(row pgx.Row) (*document.KYCDocument, error) {
	var d document.KYCDocument
	err := row.Scan(
		&d.DocumentID, &d.CaseID, &d.CustomerID, &d.TenantID,
		&d.DocumentType, &d.DocumentNumber, &d.IssuingCountry,
		&d.IssuedAt, &d.ExpiresAt,
		&d.StorageRef, &d.MimeType, &d.FileSizeBytes,
		&d.Status, &d.RejectionReason, &d.VerifiedAt,
		&d.CorrelationID, &d.TraceID,
		&d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("document scan: %w", err)
	}
	return &d, nil
}

func (r *documentRepository) ListByCaseID(ctx context.Context, tenantID, caseID string) ([]*document.KYCDocument, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT document_id, case_id, customer_id, tenant_id,
		       document_type, COALESCE(document_number,''), COALESCE(issuing_country,''),
		       issued_at, expires_at,
		       storage_ref, COALESCE(mime_type,''), file_size_bytes,
		       status, COALESCE(rejection_reason,''), verified_at,
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       created_at, updated_at
		FROM kyc.documents
		WHERE case_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY created_at ASC
	`, caseID, tenantID)
	if err != nil {
		return nil, fmt.Errorf("document list by case: %w", err)
	}
	defer rows.Close()
	return r.scanRows(rows)
}

func (r *documentRepository) ListByCustomerID(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*document.KYCDocument, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `
		SELECT document_id, case_id, customer_id, tenant_id,
		       document_type, COALESCE(document_number,''), COALESCE(issuing_country,''),
		       issued_at, expires_at,
		       storage_ref, COALESCE(mime_type,''), file_size_bytes,
		       status, COALESCE(rejection_reason,''), verified_at,
		       COALESCE(correlation_id,''), COALESCE(trace_id,''),
		       created_at, updated_at
		FROM kyc.documents
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY created_at DESC LIMIT $3 OFFSET $4
	`, customerID, tenantID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("document list by customer: %w", err)
	}
	defer rows.Close()
	return r.scanRows(rows)
}

func (r *documentRepository) scanRows(rows pgx.Rows) ([]*document.KYCDocument, error) {
	var docs []*document.KYCDocument
	for rows.Next() {
		var d document.KYCDocument
		if err := rows.Scan(
			&d.DocumentID, &d.CaseID, &d.CustomerID, &d.TenantID,
			&d.DocumentType, &d.DocumentNumber, &d.IssuingCountry,
			&d.IssuedAt, &d.ExpiresAt,
			&d.StorageRef, &d.MimeType, &d.FileSizeBytes,
			&d.Status, &d.RejectionReason, &d.VerifiedAt,
			&d.CorrelationID, &d.TraceID,
			&d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("document row scan: %w", err)
		}
		docs = append(docs, &d)
	}
	return docs, rows.Err()
}

func (r *documentRepository) Update(ctx context.Context, d *document.KYCDocument) error {
	db := GetQueryer(ctx, r.pool)
	d.UpdatedAt = time.Now().UTC()
	cmd, err := db.Exec(ctx, `
		UPDATE kyc.documents
		SET status=$1, rejection_reason=$2, verified_at=$3, updated_at=$4
		WHERE document_id=$5::uuid AND tenant_id=$6::uuid
	`, d.Status, d.RejectionReason, d.VerifiedAt, d.UpdatedAt,
		d.DocumentID, d.TenantID)
	if err != nil {
		return fmt.Errorf("document update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return document.ErrDocumentNotFound
	}
	return nil
}
