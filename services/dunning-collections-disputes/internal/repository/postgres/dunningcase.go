package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/dunning-collections-disputes/internal/domain/dunningcase"
	"zoikonex/dunning-collections-disputes/internal/domain/policy"
)

type dunningCaseRepository struct{ pool *pgxpool.Pool }

func NewDunningCaseRepository(pool *pgxpool.Pool) dunningcase.Repository {
	return &dunningCaseRepository{pool: pool}
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefStr(src *string, dst *string) {
	if src != nil {
		*dst = *src
	}
}

func (r *dunningCaseRepository) Create(ctx context.Context, dc *dunningcase.DunningCase) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	dc.CreatedAt = now
	dc.UpdatedAt = now
	if dc.Version == 0 {
		dc.Version = 1
	}

	return db.QueryRow(ctx, `
		INSERT INTO dunning.cases (
			tenant_id, brand_id, jurisdiction_code, data_residency_region,
			invoice_id, customer_id, account_id,
			overdue_amount_minor_units, currency_code,
			status, retry_count,
			last_retry_at, grace_period_ends_at, restricted_at, suspended_at,
			next_action_due_at, collections_ref,
			resolved_at, resolution_reason, write_off_journal_id,
			correlation_id, causation_id, created_by, updated_by, version, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3, $4,
			$5::uuid, NULLIF($6,'')::uuid, NULLIF($7,'')::uuid,
			$8, $9,
			$10, $11,
			$12, $13, $14, $15,
			$16, NULLIF($17,''),
			$18, NULLIF($19,''), $20,
			NULLIF($21,''), NULLIF($22,''), $23, $24, $25, $26, $27
		) RETURNING dunning_case_id`,
		dc.TenantID, dc.BrandID, dc.JurisdictionCode, dc.DataResidencyRegion,
		dc.InvoiceID, dc.CustomerID, dc.AccountID,
		dc.OverdueAmountMinorUnits, dc.CurrencyCode,
		dc.Status, dc.RetryCount,
		dc.LastRetryAt, dc.GracePeriodEndsAt, dc.RestrictedAt, dc.SuspendedAt,
		dc.NextActionDueAt, dc.CollectionsRef,
		dc.ResolvedAt, dc.ResolutionReason, nilIfEmpty(dc.WriteOffJournalID),
		dc.CorrelationID, dc.CausationID, dc.CreatedBy, dc.UpdatedBy, dc.Version, now, now,
	).Scan(&dc.ID)
}

func (r *dunningCaseRepository) GetByID(ctx context.Context, tenantID, id string) (*dunningcase.DunningCase, error) {
	db := GetQueryer(ctx, r.pool)
	dc := &dunningcase.DunningCase{}
	var customerID, accountID, collectionsRef, resolutionReason, writeOffJournalID, correlationID, causationID *string

	err := db.QueryRow(ctx, `
		SELECT dunning_case_id, tenant_id, brand_id, jurisdiction_code, data_residency_region,
		       invoice_id, customer_id, account_id,
		       overdue_amount_minor_units, currency_code, status,
		       retry_count, last_retry_at, grace_period_ends_at, restricted_at, suspended_at,
		       next_action_due_at, collections_ref,
		       resolved_at, resolution_reason, write_off_journal_id,
		       correlation_id, causation_id, created_by, updated_by, version, created_at, updated_at
		FROM dunning.cases
		WHERE dunning_case_id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID,
	).Scan(
		&dc.ID, &dc.TenantID, &dc.BrandID, &dc.JurisdictionCode, &dc.DataResidencyRegion,
		&dc.InvoiceID, &customerID, &accountID,
		&dc.OverdueAmountMinorUnits, &dc.CurrencyCode, &dc.Status,
		&dc.RetryCount, &dc.LastRetryAt, &dc.GracePeriodEndsAt, &dc.RestrictedAt, &dc.SuspendedAt,
		&dc.NextActionDueAt, &collectionsRef,
		&dc.ResolvedAt, &resolutionReason, &writeOffJournalID,
		&correlationID, &causationID, &dc.CreatedBy, &dc.UpdatedBy, &dc.Version, &dc.CreatedAt, &dc.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	derefStr(customerID, &dc.CustomerID)
	derefStr(accountID, &dc.AccountID)
	derefStr(collectionsRef, &dc.CollectionsRef)
	derefStr(resolutionReason, &dc.ResolutionReason)
	derefStr(writeOffJournalID, &dc.WriteOffJournalID)
	derefStr(correlationID, &dc.CorrelationID)
	derefStr(causationID, &dc.CausationID)

	p := policy.Resolve(dc.JurisdictionCode)
	dc.JurisdictionPolicy = &p
	return dc, nil
}

func (r *dunningCaseRepository) Update(ctx context.Context, dc *dunningcase.DunningCase) error {
	db := GetQueryer(ctx, r.pool)
	dc.UpdatedAt = time.Now().UTC()

	tag, err := db.Exec(ctx, `
		UPDATE dunning.cases SET
			status               = $1,
			retry_count          = $2,
			last_retry_at        = $3,
			grace_period_ends_at = $4,
			restricted_at        = $5,
			suspended_at         = $6,
			next_action_due_at   = $7,
			collections_ref      = NULLIF($8,''),
			resolved_at          = $9,
			resolution_reason    = NULLIF($10,''),
			write_off_journal_id = $11,
			updated_by           = $12,
			version              = version + 1,
			updated_at           = $13
		WHERE dunning_case_id = $14::uuid AND tenant_id = $15::uuid AND version = $16`,
		dc.Status,
		dc.RetryCount, dc.LastRetryAt, dc.GracePeriodEndsAt, dc.RestrictedAt, dc.SuspendedAt,
		dc.NextActionDueAt, dc.CollectionsRef,
		dc.ResolvedAt, dc.ResolutionReason, nilIfEmpty(dc.WriteOffJournalID),
		dc.UpdatedBy, dc.UpdatedAt,
		dc.ID, dc.TenantID, dc.Version-1,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return dunningcase.ErrConcurrencyConflict
	}
	return nil
}

func (r *dunningCaseRepository) List(ctx context.Context, tenantID, status, invoiceID string, limit, offset int) ([]dunningcase.DunningCase, error) {
	db := GetQueryer(ctx, r.pool)
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	query := `SELECT dunning_case_id, tenant_id, invoice_id, customer_id,
	                 jurisdiction_code, overdue_amount_minor_units, currency_code,
	                 status, retry_count, grace_period_ends_at, next_action_due_at,
	                 resolved_at, created_at, updated_at, version
	          FROM dunning.cases WHERE tenant_id = $1::uuid`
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

	var out []dunningcase.DunningCase
	for rows.Next() {
		var dc dunningcase.DunningCase
		var customerID *string
		if err := rows.Scan(
			&dc.ID, &dc.TenantID, &dc.InvoiceID, &customerID,
			&dc.JurisdictionCode, &dc.OverdueAmountMinorUnits, &dc.CurrencyCode,
			&dc.Status, &dc.RetryCount, &dc.GracePeriodEndsAt, &dc.NextActionDueAt,
			&dc.ResolvedAt, &dc.CreatedAt, &dc.UpdatedAt, &dc.Version,
		); err != nil {
			return nil, err
		}
		derefStr(customerID, &dc.CustomerID)
		p := policy.Resolve(dc.JurisdictionCode)
		dc.JurisdictionPolicy = &p
		out = append(out, dc)
	}
	return out, rows.Err()
}
