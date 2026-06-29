package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrConcurrencyConflict is returned when an optimistic-lock update affects no
// rows (version mismatch).
var ErrConcurrencyConflict = errors.New("concurrency conflict: entity version mismatch")

type contextKey string

const txKey contextKey = "pgx_tx"

type Queryer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

type pgxTxManager struct {
	pool *pgxpool.Pool
}

func NewTxManager(pool *pgxpool.Pool) TxManager {
	return &pgxTxManager{pool: pool}
}

func (m *pgxTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := txFromContext(ctx); ok {
		return fn(ctx)
	}

	tx, err := m.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(ctx)
			panic(p)
		}
	}()

	// Bind the tenant into the Postgres session so row-level security policies
	// (which key on current_setting('app.current_tenant_id')) are enforced for
	// every statement in this transaction. The `true` makes it transaction-local
	// (reset on commit/rollback), which is required because the pool reuses
	// connections. Inert until the app connects as a non-superuser role with
	// FORCE ROW LEVEL SECURITY — see RLS remediation.
	if tenantID := GetTenantID(ctx); tenantID != "" {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantID); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("failed to set tenant context for RLS: %w", err)
		}
	}

	ctxWithTx := context.WithValue(ctx, txKey, tx)
	if err := fn(ctxWithTx); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return fmt.Errorf("failed to rollback (original: %v): %w", err, rbErr)
		}
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit: %w", err)
	}
	return nil
}

func txFromContext(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey).(pgx.Tx)
	return tx, ok
}

func GetQueryer(ctx context.Context, pool *pgxpool.Pool) Queryer {
	if tx, ok := txFromContext(ctx); ok {
		return tx
	}
	return pool
}
