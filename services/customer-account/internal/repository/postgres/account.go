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

type accountRepository struct {
	pool *pgxpool.Pool
}

func NewAccountRepository(pool *pgxpool.Pool) account.AccountRepository {
	return &accountRepository{pool: pool}
}

func (r *accountRepository) Create(ctx context.Context, a *account.Account) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = now
	}

	var parentID *string
	if a.ParentAccountID != "" {
		parentID = &a.ParentAccountID
	}

	query := `
		INSERT INTO customer.accounts
			(account_id, customer_id, tenant_id, brand_id, account_number, account_type,
			 currency_code, account_status, credit_limit, parent_account_id,
			 trace_id, correlation_id, evidence_id, created_at, updated_at)
		VALUES
			(COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4::uuid,
			 $5, $6, $7, $8, $9, $10::uuid, $11, $12, $13, $14, $15)
		RETURNING account_id, created_at, updated_at
	`

	err := db.QueryRow(ctx, query,
		a.AccountID, a.CustomerID, a.TenantID, a.BrandID, a.AccountNumber, a.AccountType,
		a.CurrencyCode, a.AccountStatus, a.CreditLimit, parentID,
		a.TraceID, a.CorrelationID, a.EvidenceID, a.CreatedAt, a.UpdatedAt,
	).Scan(&a.AccountID, &a.CreatedAt, &a.UpdatedAt)

	if err != nil {
		return fmt.Errorf("account create: %w", err)
	}
	return nil
}

func (r *accountRepository) GetByID(ctx context.Context, tenantID, accountID string) (*account.Account, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT account_id, customer_id, tenant_id, brand_id, account_number, account_type,
		       currency_code, account_status, credit_limit, parent_account_id,
		       trace_id, correlation_id, evidence_id, created_at, updated_at
		FROM customer.accounts
		WHERE account_id=$1::uuid AND tenant_id=$2::uuid
	`
	var a account.Account
	var parentID *string
	err := db.QueryRow(ctx, query, accountID, tenantID).Scan(
		&a.AccountID, &a.CustomerID, &a.TenantID, &a.BrandID, &a.AccountNumber, &a.AccountType,
		&a.CurrencyCode, &a.AccountStatus, &a.CreditLimit, &parentID,
		&a.TraceID, &a.CorrelationID, &a.EvidenceID, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("account get: %w", err)
	}
	if parentID != nil {
		a.ParentAccountID = *parentID
	}
	return &a, nil
}

func (r *accountRepository) Update(ctx context.Context, a *account.Account) error {
	db := GetQueryer(ctx, r.pool)
	a.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE customer.accounts
		SET account_status=$1, credit_limit=$2, updated_at=$3
		WHERE account_id=$4::uuid AND tenant_id=$5::uuid
	`
	cmd, err := db.Exec(ctx, query,
		a.AccountStatus, a.CreditLimit, a.UpdatedAt, a.AccountID, a.TenantID,
	)
	if err != nil {
		return fmt.Errorf("account update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("account not found or tenant mismatch")
	}
	return nil
}

func (r *accountRepository) ListByCustomer(ctx context.Context, tenantID, customerID string) ([]account.Account, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT account_id, customer_id, tenant_id, brand_id, account_number, account_type,
		       currency_code, account_status, credit_limit, parent_account_id,
		       trace_id, correlation_id, evidence_id, created_at, updated_at
		FROM customer.accounts
		WHERE customer_id=$1::uuid AND tenant_id=$2::uuid
		ORDER BY created_at ASC
	`
	rows, err := db.Query(ctx, query, customerID, tenantID)
	if err != nil {
		return nil, fmt.Errorf("account list: %w", err)
	}
	defer rows.Close()

	var accounts []account.Account
	for rows.Next() {
		var a account.Account
		var parentID *string
		if err := rows.Scan(
			&a.AccountID, &a.CustomerID, &a.TenantID, &a.BrandID, &a.AccountNumber, &a.AccountType,
			&a.CurrencyCode, &a.AccountStatus, &a.CreditLimit, &parentID,
			&a.TraceID, &a.CorrelationID, &a.EvidenceID, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if parentID != nil {
			a.ParentAccountID = *parentID
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}
