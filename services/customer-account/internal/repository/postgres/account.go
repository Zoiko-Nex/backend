package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/customer-account/internal/domain/account"
)

// accountRepository persists the Account aggregate against the post-ADR-011 schema.
//
// MONEY (ZN-ADR-011): the legacy credit_limit NUMERIC column was migrated to
// credit_limit_minor_units (BIGINT) + credit_limit_currency_code in migration
// 000002. This repo reads/writes only the integer-minor-unit columns; it never
// touches a float credit_limit.
type accountRepository struct {
	pool *pgxpool.Pool
}

func NewAccountRepository(pool *pgxpool.Pool) account.AccountRepository {
	return &accountRepository{pool: pool}
}

// accountColumns is the canonical SELECT column list. Nullable text columns are
// COALESCEd to '' so they scan into plain Go strings.
const accountColumns = `
	account_id, customer_id, tenant_id, brand_id, account_number, account_type,
	currency_code, account_status, parent_account_id,
	COALESCE(credit_limit_minor_units,0), COALESCE(credit_limit_currency_code,''),
	data_residency_region, COALESCE(jurisdiction_code,''), version, COALESCE(source_system,''),
	COALESCE(causation_id,''), COALESCE(created_by,''), COALESCE(updated_by,''),
	deleted_at, COALESCE(deleted_by,''), effective_from, effective_to,
	COALESCE(trace_id,''), COALESCE(correlation_id,''), COALESCE(evidence_id,''),
	created_at, updated_at`

func (r *accountRepository) Create(ctx context.Context, a *account.Account) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = now
	}
	if a.Version == 0 {
		a.Version = 1
	}

	var parentID *string
	if a.ParentAccountID != "" {
		parentID = &a.ParentAccountID
	}

	query := `
		INSERT INTO customer.accounts
			(account_id, customer_id, tenant_id, brand_id, account_number, account_type,
			 currency_code, account_status, parent_account_id,
			 credit_limit_minor_units, credit_limit_currency_code,
			 data_residency_region, jurisdiction_code, version, source_system,
			 causation_id, created_by, updated_by, effective_from, effective_to,
			 trace_id, correlation_id, evidence_id, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid,
			 $5, $6, $7, $8, $9::uuid, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20,
			 $21, $22, $23, $24, $25)
		RETURNING account_id, created_at, updated_at
	`
	err := db.QueryRow(ctx, query,
		a.AccountID, a.CustomerID, a.TenantID, a.BrandID, a.AccountNumber, a.AccountType,
		a.CurrencyCode, a.AccountStatus, parentID,
		a.CreditLimitMinorUnits, nullStr(a.CreditLimitCurrencyCode),
		a.DataResidencyRegion, nullStr(a.JurisdictionCode), a.Version, nullStr(a.SourceSystem),
		nullStr(a.CausationID), nullStr(a.CreatedBy), nullStr(a.UpdatedBy), a.EffectiveFrom, a.EffectiveTo,
		nullStr(a.TraceID), nullStr(a.CorrelationID), nullStr(a.EvidenceID), a.CreatedAt, a.UpdatedAt,
	).Scan(&a.AccountID, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return fmt.Errorf("account create: %w", err)
	}
	return nil
}

func (r *accountRepository) GetByID(ctx context.Context, tenantID, accountID string) (*account.Account, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + accountColumns + `
		FROM customer.accounts
		WHERE account_id=$1::uuid AND tenant_id=$2::uuid AND deleted_at IS NULL`
	a, err := scanAccount(db.QueryRow(ctx, query, accountID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("account get: %w", err)
	}
	return a, nil
}

// Update persists a state/credit-limit change with optimistic locking (ZN-ADR-004).
// Domain mutators have already incremented a.Version, so the guard matches a.Version-1.
func (r *accountRepository) Update(ctx context.Context, a *account.Account) error {
	db := GetQueryer(ctx, r.pool)
	a.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE customer.accounts
		SET account_status=$1, credit_limit_minor_units=$2, credit_limit_currency_code=$3,
		    version=$4, causation_id=$5, updated_by=$6, effective_to=$7, evidence_id=$8,
		    updated_at=$9
		WHERE account_id=$10::uuid AND tenant_id=$11::uuid AND version=$12
	`
	cmd, err := db.Exec(ctx, query,
		a.AccountStatus, a.CreditLimitMinorUnits, nullStr(a.CreditLimitCurrencyCode),
		a.Version, nullStr(a.CausationID), nullStr(a.UpdatedBy), a.EffectiveTo, nullStr(a.EvidenceID),
		a.UpdatedAt, a.AccountID, a.TenantID, a.Version-1,
	)
	if err != nil {
		return fmt.Errorf("account update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return account.ErrVersionConflict
	}
	return nil
}

func (r *accountRepository) ListByCustomer(ctx context.Context, tenantID, customerID string) ([]account.Account, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + accountColumns + `
		FROM customer.accounts
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid AND deleted_at IS NULL
		ORDER BY created_at ASC`
	rows, err := db.Query(ctx, query, customerID, tenantID)
	if err != nil {
		return nil, fmt.Errorf("account list: %w", err)
	}
	defer rows.Close()

	var accounts []account.Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, *a)
	}
	return accounts, rows.Err()
}

func scanAccount(row pgx.Row) (*account.Account, error) {
	var a account.Account
	var parentID *string
	err := row.Scan(
		&a.AccountID, &a.CustomerID, &a.TenantID, &a.BrandID, &a.AccountNumber, &a.AccountType,
		&a.CurrencyCode, &a.AccountStatus, &parentID,
		&a.CreditLimitMinorUnits, &a.CreditLimitCurrencyCode,
		&a.DataResidencyRegion, &a.JurisdictionCode, &a.Version, &a.SourceSystem,
		&a.CausationID, &a.CreatedBy, &a.UpdatedBy,
		&a.DeletedAt, &a.DeletedBy, &a.EffectiveFrom, &a.EffectiveTo,
		&a.TraceID, &a.CorrelationID, &a.EvidenceID,
		&a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if parentID != nil {
		a.ParentAccountID = *parentID
	}
	a.HasCreditLimit = a.CreditLimitMinorUnits > 0
	return &a, nil
}
