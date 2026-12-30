package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/identity-tenancy/internal/domain/passwordreset"
)

type passwordResetRepository struct {
	pool *pgxpool.Pool
}

func NewPasswordResetRepository(pool *pgxpool.Pool) passwordreset.Repository {
	return &passwordResetRepository{pool: pool}
}

func (r *passwordResetRepository) CountSince(ctx context.Context, userID string, since time.Time) (int, error) {
	db := GetQueryer(ctx, r.pool)
	// Locked first, in its own statement, so the count sees what the
	// transaction that held the lock has just added.
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "password-reset:"+userID); err != nil {
		return 0, fmt.Errorf("lock password resets: %w", err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM identity.password_resets
		WHERE user_id = $1::uuid AND created_at > $2 AND status <> 'Failed'`, userID, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("count password resets: %w", err)
	}
	return n, nil
}

func (r *passwordResetRepository) Create(ctx context.Context, p *passwordreset.Reset) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `INSERT INTO identity.password_resets
		(id, tenant_id, brand_id, user_id, kind, token_hash, status, expires_at, created_at, created_by, updated_at, updated_by, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $9, $10, NULLIF($11, ''))`,
		p.ID, p.TenantID, p.BrandID, p.UserID, p.Kind, p.TokenHash, p.Status, p.ExpiresAt, p.CreatedAt, p.CreatedBy, GetCorrelationID(ctx))
	if err != nil {
		return fmt.Errorf("create password reset: %w", err)
	}
	return nil
}

func (r *passwordResetRepository) MarkFailed(ctx context.Context, id string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE identity.password_resets
		SET status = 'Failed', version = version + 1, updated_at = NOW() WHERE id = $1::uuid AND status = 'Pending'`, id)
	if err != nil {
		return fmt.Errorf("mark password reset failed: %w", err)
	}
	return nil
}

func (r *passwordResetRepository) GetByTokenHash(ctx context.Context, hash string) (*passwordreset.Reset, error) {
	var p passwordreset.Reset
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT id::text, tenant_id::text, brand_id::text, user_id::text, kind, token_hash, status, expires_at, created_by, created_at
		FROM identity.password_resets WHERE token_hash = $1`, hash).
		Scan(&p.ID, &p.TenantID, &p.BrandID, &p.UserID, &p.Kind, &p.TokenHash, &p.Status, &p.ExpiresAt, &p.CreatedBy, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read password reset: %w", err)
	}
	return &p, nil
}

func (r *passwordResetRepository) Use(ctx context.Context, p *passwordreset.Reset, at time.Time) (bool, error) {
	db := GetQueryer(ctx, r.pool)
	cmd, err := db.Exec(ctx, `UPDATE identity.password_resets
		SET status = 'Used', used_at = $2, version = version + 1, updated_at = $2, updated_by = user_id::text
		WHERE id = $1::uuid AND status = 'Pending' AND expires_at > $2`, p.ID, at)
	if err != nil {
		return false, fmt.Errorf("use password reset: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := db.Exec(ctx, `UPDATE identity.password_resets
		SET status = 'Cancelled', version = version + 1, updated_at = $2, updated_by = user_id::text
		WHERE user_id = $1::uuid AND status = 'Pending'`, p.UserID, at); err != nil {
		return false, fmt.Errorf("cancel other password resets: %w", err)
	}
	return true, nil
}
