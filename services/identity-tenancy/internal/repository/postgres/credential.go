package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/user"
)

type credentialRepository struct {
	pool *pgxpool.Pool
}

func NewCredentialRepository(pool *pgxpool.Pool) user.CredentialRepository {
	return &credentialRepository{pool: pool}
}

func (r *credentialRepository) Create(ctx context.Context, auth *user.Authenticator) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := auth.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	query := `
		INSERT INTO credential.authenticators (id, identity_id, password_hash, mfa_secret, failure_count, locked_until, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, NULLIF($4, ''), $5, $6, $7)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		auth.ID,
		auth.IdentityID,
		auth.PasswordHash,
		auth.MFASecret,
		auth.FailureCount,
		auth.LockedUntil,
		createdAt,
	).Scan(&auth.ID, &auth.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create authenticator: %w", err)
	}

	return nil
}

func (r *credentialRepository) GetByID(ctx context.Context, id string) (*user.Authenticator, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, identity_id, password_hash, mfa_secret, failure_count, locked_until, created_at, sessions_valid_after
		FROM credential.authenticators
		WHERE id = $1::uuid
	`

	var auth user.Authenticator
	var idUUID, identityUUID string
	var mfaSecret *string // nullable: users without MFA have NULL mfa_secret
	err := db.QueryRow(ctx, query, id).Scan(
		&idUUID,
		&identityUUID,
		&auth.PasswordHash,
		&mfaSecret,
		&auth.FailureCount,
		&auth.LockedUntil,
		&auth.CreatedAt,
		&auth.SessionsValidAfter,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get authenticator by ID: %w", err)
	}
	auth.ID = idUUID
	auth.IdentityID = identityUUID
	if mfaSecret != nil {
		auth.MFASecret = *mfaSecret
	}

	histories, err := r.GetPasswordHistory(ctx, auth.ID, 5)
	if err != nil {
		return nil, err
	}
	auth.PasswordHistory = histories

	webauthns, err := r.getWebAuthns(ctx, db, auth.ID)
	if err != nil {
		return nil, err
	}
	auth.WebAuthnCredentials = webauthns

	return &auth, nil
}

func (r *credentialRepository) GetByIdentityID(ctx context.Context, identityID string) (*user.Authenticator, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, identity_id, password_hash, mfa_secret, failure_count, locked_until, created_at, sessions_valid_after
		FROM credential.authenticators
		WHERE identity_id = $1::uuid
		FOR UPDATE -- Update writes the whole row, so a sign-in must not undo a password change
	`

	var auth user.Authenticator
	var idUUID, identityUUID string
	var mfaSecret *string // nullable: users without MFA have NULL mfa_secret
	err := db.QueryRow(ctx, query, identityID).Scan(
		&idUUID,
		&identityUUID,
		&auth.PasswordHash,
		&mfaSecret,
		&auth.FailureCount,
		&auth.LockedUntil,
		&auth.CreatedAt,
		&auth.SessionsValidAfter,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get authenticator by identity ID: %w", err)
	}
	auth.ID = idUUID
	auth.IdentityID = identityUUID
	if mfaSecret != nil {
		auth.MFASecret = *mfaSecret
	}

	histories, err := r.GetPasswordHistory(ctx, auth.ID, 5)
	if err != nil {
		return nil, err
	}
	auth.PasswordHistory = histories

	webauthns, err := r.getWebAuthns(ctx, db, auth.ID)
	if err != nil {
		return nil, err
	}
	auth.WebAuthnCredentials = webauthns

	return &auth, nil
}

func (r *credentialRepository) Update(ctx context.Context, auth *user.Authenticator) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE credential.authenticators
		SET password_hash = $1, mfa_secret = $2, failure_count = $3, locked_until = $4, sessions_valid_after = $6
		WHERE id = $5::uuid
	`

	_, err := db.Exec(ctx, query,
		auth.PasswordHash,
		auth.MFASecret,
		auth.FailureCount,
		auth.LockedUntil,
		auth.ID,
		auth.SessionsValidAfter,
	)
	if err != nil {
		return fmt.Errorf("failed to update authenticator: %w", err)
	}

	return nil
}

func (r *credentialRepository) AddPasswordHistory(ctx context.Context, history *user.PasswordHistory) error {
	db := GetQueryer(ctx, r.pool)

	setAt := history.SetAt
	if setAt.IsZero() {
		setAt = time.Now().UTC()
	}

	query := `
		INSERT INTO credential.password_history (id, authenticator_id, password_hash, set_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4)
		RETURNING id, set_at
	`

	err := db.QueryRow(ctx, query,
		history.ID,
		history.AuthenticatorID,
		history.PasswordHash,
		setAt,
	).Scan(&history.ID, &history.SetAt)

	if err != nil {
		return fmt.Errorf("failed to add password history: %w", err)
	}

	return nil
}

func (r *credentialRepository) GetPasswordHistory(ctx context.Context, authenticatorID string, limit int) ([]user.PasswordHistory, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, authenticator_id, password_hash, set_at
		FROM credential.password_history
		WHERE authenticator_id = $1::uuid
		ORDER BY set_at DESC
		LIMIT $2
	`

	rows, err := db.Query(ctx, query, authenticatorID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query password history: %w", err)
	}
	defer rows.Close()

	var histories []user.PasswordHistory
	for rows.Next() {
		var h user.PasswordHistory
		var idUUID, authUUID string
		err := rows.Scan(
			&idUUID,
			&authUUID,
			&h.PasswordHash,
			&h.SetAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan password history row: %w", err)
		}
		h.ID = idUUID
		h.AuthenticatorID = authUUID
		histories = append(histories, h)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during password history rows iteration: %w", err)
	}

	return histories, nil
}

func (r *credentialRepository) AddWebAuthn(ctx context.Context, cred *user.WebAuthnCredential) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := cred.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	query := `
		INSERT INTO credential.webauthn_credentials (id, authenticator_id, key_id, public_key, counter, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		cred.ID,
		cred.AuthenticatorID,
		cred.KeyID,
		cred.PublicKey,
		cred.Counter,
		createdAt,
	).Scan(&cred.ID, &cred.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to add WebAuthn credential: %w", err)
	}

	return nil
}

func (r *credentialRepository) GetWebAuthnByKeyID(ctx context.Context, authenticatorID, keyID string) (*user.WebAuthnCredential, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, authenticator_id, key_id, public_key, counter, created_at
		FROM credential.webauthn_credentials
		WHERE authenticator_id = $1::uuid AND key_id = $2
	`

	var cred user.WebAuthnCredential
	var idUUID, authUUID string
	err := db.QueryRow(ctx, query, authenticatorID, keyID).Scan(
		&idUUID,
		&authUUID,
		&cred.KeyID,
		&cred.PublicKey,
		&cred.Counter,
		&cred.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get WebAuthn credential by key_id: %w", err)
	}
	cred.ID = idUUID
	cred.AuthenticatorID = authUUID

	return &cred, nil
}

func (r *credentialRepository) UpdateWebAuthnCounter(ctx context.Context, id string, counter int) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE credential.webauthn_credentials
		SET counter = $1
		WHERE id = $2::uuid
	`

	_, err := db.Exec(ctx, query, counter, id)
	if err != nil {
		return fmt.Errorf("failed to update WebAuthn counter: %w", err)
	}

	return nil
}

func (r *credentialRepository) getWebAuthns(ctx context.Context, db Queryer, authenticatorID string) ([]user.WebAuthnCredential, error) {
	query := `
		SELECT id, authenticator_id, key_id, public_key, counter, created_at
		FROM credential.webauthn_credentials
		WHERE authenticator_id = $1::uuid
	`

	rows, err := db.Query(ctx, query, authenticatorID)
	if err != nil {
		return nil, fmt.Errorf("failed to query WebAuthn credentials: %w", err)
	}
	defer rows.Close()

	var credentials []user.WebAuthnCredential
	for rows.Next() {
		var cred user.WebAuthnCredential
		var idUUID, authUUID string
		err := rows.Scan(
			&idUUID,
			&authUUID,
			&cred.KeyID,
			&cred.PublicKey,
			&cred.Counter,
			&cred.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan WebAuthn credential row: %w", err)
		}
		cred.ID = idUUID
		cred.AuthenticatorID = authUUID
		credentials = append(credentials, cred)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during WebAuthn credentials rows iteration: %w", err)
	}

	return credentials, nil
}
