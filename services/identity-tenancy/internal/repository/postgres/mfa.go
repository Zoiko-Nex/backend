package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/mfa"
)

type mfaRepository struct {
	pool *pgxpool.Pool
}

func NewMFARepository(pool *pgxpool.Pool) mfa.Repository {
	return &mfaRepository{pool: pool}
}

func (r *mfaRepository) GetEnrolment(ctx context.Context, identityID string) (*mfa.Enrolment, error) {
	db := GetQueryer(ctx, r.pool)

	var (
		e                mfa.Enrolment
		secret           *string
		pendingSecret    *string
		pendingStartedAt *time.Time
		enrolledAt       *time.Time
	)

	err := db.QueryRow(ctx, `
		SELECT id, identity_id, mfa_secret, mfa_pending_secret, mfa_pending_started_at, mfa_enrolled_at
		FROM credential.authenticators
		WHERE identity_id = $1::uuid
	`, identityID).Scan(&e.AuthenticatorID, &e.IdentityID, &secret, &pendingSecret, &pendingStartedAt, &enrolledAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read MFA enrolment: %w", err)
	}

	if secret != nil {
		e.Secret = *secret
	}
	if pendingSecret != nil {
		e.PendingSecret = *pendingSecret
	}
	e.PendingStartedAt = pendingStartedAt
	e.EnrolledAt = enrolledAt
	return &e, nil
}

func (r *mfaRepository) SetPendingSecret(ctx context.Context, identityID, secret string, startedAt time.Time) error {
	db := GetQueryer(ctx, r.pool)

	cmd, err := db.Exec(ctx, `
		UPDATE credential.authenticators
		SET mfa_pending_secret = $1, mfa_pending_started_at = $2
		WHERE identity_id = $3::uuid
	`, secret, startedAt, identityID)
	if err != nil {
		return fmt.Errorf("failed to store pending MFA secret: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return mfa.ErrNoCredential
	}
	return nil
}

// ActivateEnrolment promotes the pending secret only if it is still the one
// the caller verified. Without that guard, two overlapping enrolments (a user
// who opened the dialog twice) could confirm code A and activate secret B,
// leaving the account demanding codes from an entry the user never scanned.
func (r *mfaRepository) ActivateEnrolment(ctx context.Context, identityID, pendingSecret string, at time.Time) (bool, error) {
	db := GetQueryer(ctx, r.pool)

	cmd, err := db.Exec(ctx, `
		UPDATE credential.authenticators
		SET mfa_secret = mfa_pending_secret,
		    mfa_enrolled_at = $1,
		    mfa_pending_secret = NULL,
		    mfa_pending_started_at = NULL
		WHERE identity_id = $2::uuid AND mfa_pending_secret = $3
	`, at, identityID, pendingSecret)
	if err != nil {
		return false, fmt.Errorf("failed to activate MFA enrolment: %w", err)
	}
	return cmd.RowsAffected() > 0, nil
}

func (r *mfaRepository) DisableEnrolment(ctx context.Context, identityID string) error {
	db := GetQueryer(ctx, r.pool)

	// Recovery codes cascade from the authenticator row, which is not deleted
	// here, so they are cleared explicitly: codes left behind would still open
	// an account whose owner believes MFA is off.
	if _, err := db.Exec(ctx, `
		DELETE FROM credential.mfa_recovery_codes
		WHERE authenticator_id IN (SELECT id FROM credential.authenticators WHERE identity_id = $1::uuid)
	`, identityID); err != nil {
		return fmt.Errorf("failed to clear recovery codes: %w", err)
	}

	cmd, err := db.Exec(ctx, `
		UPDATE credential.authenticators
		SET mfa_secret = NULL, mfa_enrolled_at = NULL, mfa_pending_secret = NULL, mfa_pending_started_at = NULL
		WHERE identity_id = $1::uuid
	`, identityID)
	if err != nil {
		return fmt.Errorf("failed to disable MFA: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return mfa.ErrNoCredential
	}
	return nil
}

func (r *mfaRepository) ReplaceRecoveryCodes(ctx context.Context, authenticatorID string, codeHashes []string) error {
	db := GetQueryer(ctx, r.pool)

	if _, err := db.Exec(ctx, `DELETE FROM credential.mfa_recovery_codes WHERE authenticator_id = $1::uuid`, authenticatorID); err != nil {
		return fmt.Errorf("failed to clear previous recovery codes: %w", err)
	}
	for _, h := range codeHashes {
		if _, err := db.Exec(ctx, `
			INSERT INTO credential.mfa_recovery_codes (authenticator_id, code_hash)
			VALUES ($1::uuid, $2)
		`, authenticatorID, h); err != nil {
			return fmt.Errorf("failed to store recovery code: %w", err)
		}
	}
	return nil
}

// ConsumeRecoveryCode claims one code in a single statement. A read-then-write
// would let two concurrent requests presenting the same code both succeed.
func (r *mfaRepository) ConsumeRecoveryCode(ctx context.Context, authenticatorID, codeHash string) (bool, error) {
	db := GetQueryer(ctx, r.pool)

	cmd, err := db.Exec(ctx, `
		UPDATE credential.mfa_recovery_codes
		SET used_at = NOW()
		WHERE authenticator_id = $1::uuid AND code_hash = $2 AND used_at IS NULL
	`, authenticatorID, codeHash)
	if err != nil {
		return false, fmt.Errorf("failed to consume recovery code: %w", err)
	}
	return cmd.RowsAffected() > 0, nil
}

func (r *mfaRepository) CountUnusedRecoveryCodes(ctx context.Context, authenticatorID string) (int, error) {
	db := GetQueryer(ctx, r.pool)

	var n int
	err := db.QueryRow(ctx, `
		SELECT COUNT(*) FROM credential.mfa_recovery_codes
		WHERE authenticator_id = $1::uuid AND used_at IS NULL
	`, authenticatorID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("failed to count recovery codes: %w", err)
	}
	return n, nil
}

func (r *mfaRepository) CreateChallenge(ctx context.Context, c *mfa.Challenge) error {
	db := GetQueryer(ctx, r.pool)

	err := db.QueryRow(ctx, `
		INSERT INTO credential.mfa_challenges (token_hash, identity_id, tenant_id, expires_at)
		VALUES ($1, $2::uuid, $3::uuid, $4)
		RETURNING id
	`, c.TokenHash, c.IdentityID, c.TenantID, c.ExpiresAt).Scan(&c.ID)
	if err != nil {
		return fmt.Errorf("failed to create MFA challenge: %w", err)
	}
	return nil
}

func (r *mfaRepository) GetChallenge(ctx context.Context, tokenHash string) (*mfa.Challenge, error) {
	db := GetQueryer(ctx, r.pool)

	var c mfa.Challenge
	err := db.QueryRow(ctx, `
		SELECT id, token_hash, identity_id, tenant_id, attempts, expires_at, consumed_at
		FROM credential.mfa_challenges
		WHERE token_hash = $1
	`, tokenHash).Scan(&c.ID, &c.TokenHash, &c.IdentityID, &c.TenantID, &c.Attempts, &c.ExpiresAt, &c.ConsumedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read MFA challenge: %w", err)
	}
	return &c, nil
}

func (r *mfaRepository) IncrementChallengeAttempts(ctx context.Context, id string) (int, error) {
	db := GetQueryer(ctx, r.pool)

	var attempts int
	err := db.QueryRow(ctx, `
		UPDATE credential.mfa_challenges
		SET attempts = attempts + 1
		WHERE id = $1::uuid
		RETURNING attempts
	`, id).Scan(&attempts)
	if err != nil {
		return 0, fmt.Errorf("failed to record MFA attempt: %w", err)
	}
	return attempts, nil
}

func (r *mfaRepository) ConsumeChallenge(ctx context.Context, id string, at time.Time) (bool, error) {
	db := GetQueryer(ctx, r.pool)

	cmd, err := db.Exec(ctx, `
		UPDATE credential.mfa_challenges
		SET consumed_at = $1
		WHERE id = $2::uuid AND consumed_at IS NULL
	`, at, id)
	if err != nil {
		return false, fmt.Errorf("failed to consume MFA challenge: %w", err)
	}
	return cmd.RowsAffected() > 0, nil
}

func (r *mfaRepository) LockFailures(ctx context.Context, identityID string, since time.Time) (int, error) {
	db := GetQueryer(ctx, r.pool)

	// Locked first, in its own statement, so the count includes what a
	// transaction that held the lock has just recorded.
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "mfa-step-up:"+identityID); err != nil {
		return 0, fmt.Errorf("failed to lock MFA attempts: %w", err)
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT COALESCE(SUM(attempts), 0) FROM credential.mfa_challenges
		WHERE identity_id = $1::uuid AND created_at > $2`, identityID, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count MFA attempts: %w", err)
	}
	return n, nil
}

func (r *mfaRepository) CancelChallenges(ctx context.Context, identityID string, at time.Time) error {
	if _, err := GetQueryer(ctx, r.pool).Exec(ctx, `UPDATE credential.mfa_challenges SET expires_at = $2
		WHERE identity_id = $1::uuid AND consumed_at IS NULL AND expires_at > $2`, identityID, at); err != nil {
		return fmt.Errorf("failed to cancel MFA challenges: %w", err)
	}
	return nil
}

func (r *mfaRepository) DeleteExpiredChallenges(ctx context.Context, before time.Time) (int64, error) {
	db := GetQueryer(ctx, r.pool)

	cmd, err := db.Exec(ctx, `DELETE FROM credential.mfa_challenges WHERE expires_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("failed to prune MFA challenges: %w", err)
	}
	return cmd.RowsAffected(), nil
}

// ─── Tenant security policy ──────────────────────────────────────────────────

type tenantPolicyRepository struct {
	pool *pgxpool.Pool
}

func NewTenantPolicyRepository(pool *pgxpool.Pool) mfa.TenantPolicyRepository {
	return &tenantPolicyRepository{pool: pool}
}

// RequireMFA defaults to false for a tenant with no policy row, so adding the
// table does not silently lock every existing tenant out of its own console.
func (r *tenantPolicyRepository) RequireMFA(ctx context.Context, tenantID string) (bool, error) {
	db := GetQueryer(ctx, r.pool)

	var required bool
	err := db.QueryRow(ctx, `
		SELECT require_mfa FROM tenancy.tenant_security_policy WHERE tenant_id = $1::uuid
	`, tenantID).Scan(&required)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("failed to read tenant security policy: %w", err)
	}
	return required, nil
}

func (r *tenantPolicyRepository) SetRequireMFA(ctx context.Context, tenantID string, required bool, updatedBy string) error {
	db := GetQueryer(ctx, r.pool)

	var updater any
	if updatedBy != "" {
		updater = updatedBy
	}

	_, err := db.Exec(ctx, `
		INSERT INTO tenancy.tenant_security_policy (tenant_id, require_mfa, updated_at, updated_by)
		VALUES ($1::uuid, $2, NOW(), $3::uuid)
		ON CONFLICT (tenant_id) DO UPDATE
		SET require_mfa = EXCLUDED.require_mfa, updated_at = NOW(), updated_by = EXCLUDED.updated_by
	`, tenantID, required, updater)
	if err != nil {
		return fmt.Errorf("failed to write tenant security policy: %w", err)
	}
	return nil
}
