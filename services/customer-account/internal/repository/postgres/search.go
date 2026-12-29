package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/search"
)

type searchRepository struct{ pool *pgxpool.Pool }

// NewSearchRepository finds customers and keeps the search log (migration 000015).
func NewSearchRepository(pool *pgxpool.Pool) search.Repository { return &searchRepository{pool: pool} }

func (r *searchRepository) find(ctx context.Context, tenantID, where string, arg any) ([]customer.Customer, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+customerColumns+` FROM customer.customers
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL AND erased_at IS NULL AND (`+where+`)
		ORDER BY created_at DESC LIMIT $3`, tenantID, arg, search.Limit+1)
	if err != nil {
		return nil, fmt.Errorf("customer search: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (customer.Customer, error) {
		c, err := scanCustomer(row)
		if err != nil {
			return customer.Customer{}, err
		}
		return *c, nil
	})
}

func (r *searchRepository) ByTokens(ctx context.Context, tenantID string, tokens []string) ([]customer.Customer, error) {
	return r.find(ctx, tenantID, `party_id IN (
		SELECT party_id FROM customer.parties WHERE tenant_id = $1::uuid AND pii_token = ANY($2::uuid[])
		UNION SELECT party_id FROM customer.contact_methods WHERE tenant_id = $1::uuid AND status = 'ACTIVE' AND pii_token = ANY($2::uuid[]))`, tokens)
}

func (r *searchRepository) ByAccount(ctx context.Context, tenantID, numberOrID string) ([]customer.Customer, error) {
	return r.find(ctx, tenantID, `customer_id IN (SELECT customer_id FROM customer.accounts
		WHERE tenant_id = $1::uuid AND deleted_at IS NULL AND (account_number = $2 OR account_id::text = lower($2)))`, numberOrID)
}

func (r *searchRepository) ByIDs(ctx context.Context, tenantID string, ids []string) ([]customer.Customer, error) {
	return r.find(ctx, tenantID, `customer_id::text = ANY($2::text[])`, ids)
}

func (r *searchRepository) HoldersOfLine(ctx context.Context, tenantID, number string) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT DISTINCT a.customer_id::text FROM customer.line_protections l
		JOIN customer.accounts a ON a.account_id = l.account_id AND a.tenant_id = l.tenant_id
		WHERE l.tenant_id = $1::uuid AND l.status = 'ACTIVE' AND l.deleted_at IS NULL AND l.msisdn IN ($2::text, '1' || $2::text, regexp_replace($2::text, '^1([0-9]{10})$', '\1'))`, tenantID, number)
	if err != nil {
		return nil, fmt.Errorf("line holders: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *searchRepository) Since(ctx context.Context, tenantID, actor string, from time.Time) (n int, err error) {
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT count(*) FROM customer.customer_searches
		WHERE tenant_id = $1::uuid AND searched_by = $2 AND created_at > $3`, tenantID, actor, from).Scan(&n)
	return n, err
}

func (r *searchRepository) Log(ctx context.Context, tenantID, actor string, q search.Query, customerIDs []string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO customer.customer_searches
		(tenant_id, searched_by, field, customer_ids, correlation_id) VALUES ($1::uuid, $2, $3, $4::uuid[], $5)`,
		tenantID, actor, q.By, customerIDs, nullStr(GetCorrelationID(ctx)))
	return err
}
