package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/identity-tenancy/internal/domain/invite"
)

type inviteRepository struct {
	pool *pgxpool.Pool
}

func NewInviteRepository(pool *pgxpool.Pool) invite.InviteRepository {
	return &inviteRepository{pool: pool}
}

const inviteColumns = `id, tenant_id, brand_id, email, full_name, token_hash, status, invited_by, expires_at, accepted_at, version, created_at`

func (r *inviteRepository) Create(ctx context.Context, inv *invite.Invite) error {
	db := GetQueryer(ctx, r.pool)

	if inv.Status == "" {
		inv.Status = invite.StatusPending
	}
	if inv.Version == 0 {
		inv.Version = 1
	}
	createdAt := inv.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	query := `
		INSERT INTO identity.user_invites
			(id, tenant_id, brand_id, email, full_name, token_hash, status, invited_by, expires_at, version, created_at)
		VALUES
			(COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4, $5, $6, $7,
			 NULLIF($8, '')::uuid, $9, $10, $11)
		RETURNING id, created_at
	`
	err := db.QueryRow(ctx, query,
		inv.ID,
		inv.TenantID,
		inv.BrandID,
		inv.Email,
		inv.FullName,
		inv.TokenHash,
		inv.Status,
		inv.InvitedBy,
		inv.ExpiresAt,
		inv.Version,
		createdAt,
	).Scan(&inv.ID, &inv.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to create invite: %w", err)
	}
	return nil
}

func (r *inviteRepository) GetByTokenHash(ctx context.Context, tokenHash string) (*invite.Invite, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + inviteColumns + ` FROM identity.user_invites WHERE token_hash = $1`
	return r.scanOne(db.QueryRow(ctx, query, tokenHash))
}

func (r *inviteRepository) GetPendingByEmail(ctx context.Context, tenantID, email string) (*invite.Invite, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT ` + inviteColumns + `
		FROM identity.user_invites
		WHERE tenant_id = $1::uuid AND LOWER(email) = LOWER($2) AND status = 'Pending'
		ORDER BY created_at DESC
		LIMIT 1
	`
	return r.scanOne(db.QueryRow(ctx, query, tenantID, email))
}

func (r *inviteRepository) Update(ctx context.Context, inv *invite.Invite) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := inv.Version
	newVersion := currentVersion + 1

	query := `
		UPDATE identity.user_invites
		SET status = $1, accepted_at = $2, version = $3
		WHERE id = $4::uuid AND version = $5
	`
	cmd, err := db.Exec(ctx, query,
		inv.Status,
		inv.AcceptedAt,
		newVersion,
		inv.ID,
		currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update invite: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}
	inv.Version = newVersion
	return nil
}

// rowScanner is satisfied by pgx.Row (QueryRow result).
type rowScanner interface {
	Scan(dest ...any) error
}

func (r *inviteRepository) scanOne(row rowScanner) (*invite.Invite, error) {
	var inv invite.Invite
	var invitedBy *string
	err := row.Scan(
		&inv.ID,
		&inv.TenantID,
		&inv.BrandID,
		&inv.Email,
		&inv.FullName,
		&inv.TokenHash,
		&inv.Status,
		&invitedBy,
		&inv.ExpiresAt,
		&inv.AcceptedAt,
		&inv.Version,
		&inv.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to scan invite: %w", err)
	}
	if invitedBy != nil {
		inv.InvitedBy = *invitedBy
	}
	return &inv, nil
}
