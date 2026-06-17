package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/dunning-collections-disputes/internal/domain/dispute"
)

type disputeRepository struct{ pool *pgxpool.Pool }

func NewDisputeRepository(pool *pgxpool.Pool) dispute.Repository {
	return &disputeRepository{pool: pool}
}

func (r *disputeRepository) Create(ctx context.Context, d *dispute.Dispute) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	d.CreatedAt = now
	d.UpdatedAt = now
	if d.Version == 0 {
		d.Version = 1
	}

	return db.QueryRow(ctx, `
		INSERT INTO dunning.disputes (
			tenant_id, brand_id, data_residency_region,
			invoice_id, customer_id, dunning_case_id,
			dispute_reason, description, status,
			disputed_amount_minor_units, currency_code,
			assigned_to, evidence_id, credit_note_ref,
			correlation_id, causation_id,
			created_by, updated_by, version, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3,
			$4::uuid, NULLIF($5,'')::uuid, NULLIF($6,'')::uuid,
			$7, NULLIF($8,''), $9,
			$10, $11,
			NULLIF($12,''), NULLIF($13,''), NULLIF($14,''),
			NULLIF($15,''), NULLIF($16,''),
			$17, $18, $19, $20, $21
		) RETURNING dispute_id`,
		d.TenantID, d.BrandID, d.DataResidencyRegion,
		d.InvoiceID, d.CustomerID, d.DunningCaseID,
		d.DisputeReason, d.Description, d.Status,
		d.DisputedAmountMinorUnits, d.CurrencyCode,
		d.AssignedTo, d.EvidenceID, d.CreditNoteRef,
		d.CorrelationID, d.CausationID,
		d.CreatedBy, d.UpdatedBy, d.Version, now, now,
	).Scan(&d.ID)
}

func (r *disputeRepository) GetByID(ctx context.Context, tenantID, id string) (*dispute.Dispute, error) {
	db := GetQueryer(ctx, r.pool)
	d := &dispute.Dispute{}
	var customerID, dunningCaseID, description, assignedTo, resolutionNotes, evidenceID, creditNoteRef, correlationID, causationID *string
	var brandID, dataResidencyRegion *string
	var adjustedAmount *int64

	err := db.QueryRow(ctx, `
		SELECT dispute_id, tenant_id, brand_id, data_residency_region,
		       invoice_id, customer_id, dunning_case_id,
		       dispute_reason, description, status,
		       disputed_amount_minor_units, adjusted_amount_minor_units, currency_code,
		       assigned_to, resolution_notes, evidence_id, credit_note_ref,
		       resolved_at, closed_at, correlation_id, causation_id,
		       created_by, updated_by, version, created_at, updated_at
		FROM dunning.disputes
		WHERE dispute_id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID,
	).Scan(
		&d.ID, &d.TenantID, &brandID, &dataResidencyRegion,
		&d.InvoiceID, &customerID, &dunningCaseID,
		&d.DisputeReason, &description, &d.Status,
		&d.DisputedAmountMinorUnits, &adjustedAmount, &d.CurrencyCode,
		&assignedTo, &resolutionNotes, &evidenceID, &creditNoteRef,
		&d.ResolvedAt, &d.ClosedAt, &correlationID, &causationID,
		&d.CreatedBy, &d.UpdatedBy, &d.Version, &d.CreatedAt, &d.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	derefStr(brandID, &d.BrandID)
	derefStr(dataResidencyRegion, &d.DataResidencyRegion)
	derefStr(customerID, &d.CustomerID)
	derefStr(dunningCaseID, &d.DunningCaseID)
	derefStr(description, &d.Description)
	derefStr(assignedTo, &d.AssignedTo)
	derefStr(resolutionNotes, &d.ResolutionNotes)
	derefStr(evidenceID, &d.EvidenceID)
	derefStr(creditNoteRef, &d.CreditNoteRef)
	derefStr(correlationID, &d.CorrelationID)
	derefStr(causationID, &d.CausationID)
	d.AdjustedAmountMinorUnits = adjustedAmount
	return d, nil
}

func (r *disputeRepository) Update(ctx context.Context, d *dispute.Dispute) error {
	db := GetQueryer(ctx, r.pool)
	d.UpdatedAt = time.Now().UTC()

	tag, err := db.Exec(ctx, `
		UPDATE dunning.disputes SET
			status                      = $1,
			assigned_to                 = NULLIF($2,''),
			resolution_notes            = NULLIF($3,''),
			evidence_id                 = NULLIF($4,''),
			credit_note_ref             = NULLIF($5,''),
			adjusted_amount_minor_units = $6,
			resolved_at                 = $7,
			closed_at                   = $8,
			updated_by                  = $9,
			version                     = version + 1,
			updated_at                  = $10
		WHERE dispute_id = $11::uuid AND tenant_id = $12::uuid AND version = $13`,
		d.Status, d.AssignedTo,
		d.ResolutionNotes, d.EvidenceID, d.CreditNoteRef,
		d.AdjustedAmountMinorUnits,
		d.ResolvedAt, d.ClosedAt,
		d.UpdatedBy, d.UpdatedAt,
		d.ID, d.TenantID, d.Version-1,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return dispute.ErrTerminalDispute
	}
	return nil
}

func (r *disputeRepository) List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]dispute.Dispute, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	query := `SELECT dispute_id, tenant_id, invoice_id, customer_id,
	                 dispute_reason, status,
	                 disputed_amount_minor_units, currency_code,
	                 assigned_to, resolved_at, created_at, updated_at, version
	          FROM dunning.disputes WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	n := 2
	if status != "" {
		query += fmt.Sprintf(` AND status = $%d`, n)
		args = append(args, status)
		n++
	}
	if invoiceID != "" {
		query += fmt.Sprintf(` AND invoice_id = $%d::uuid`, n)
		args = append(args, invoiceID)
		n++
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT $%d OFFSET $%d`, n, n+1)
	args = append(args, limit, offset)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []dispute.Dispute
	for rows.Next() {
		var d dispute.Dispute
		var customerID, assignedTo *string
		if err := rows.Scan(
			&d.ID, &d.TenantID, &d.InvoiceID, &customerID,
			&d.DisputeReason, &d.Status,
			&d.DisputedAmountMinorUnits, &d.CurrencyCode,
			&assignedTo, &d.ResolvedAt, &d.CreatedAt, &d.UpdatedAt, &d.Version,
		); err != nil {
			return nil, err
		}
		derefStr(customerID, &d.CustomerID)
		derefStr(assignedTo, &d.AssignedTo)
		out = append(out, d)
	}
	return out, rows.Err()
}
