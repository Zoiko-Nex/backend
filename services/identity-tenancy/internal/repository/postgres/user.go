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

// UserRepository Postgres Implementation
type userRepository struct {
	pool *pgxpool.Pool
}

func NewUserRepository(pool *pgxpool.Pool) user.UserRepository {
	return &userRepository{pool: pool}
}

func (r *userRepository) Create(ctx context.Context, u *user.User) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := u.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if u.Status == "" {
		u.Status = "Registered"
	}
	if u.Version == 0 {
		u.Version = 1
	}

	query := `
		INSERT INTO identity.users (id, tenant_id, brand_id, email, full_name, status, credential_id, version, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4, $5, $6, NULLIF($7, '')::uuid, $8, $9)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		u.ID,
		u.TenantID,
		u.BrandID,
		u.Email,
		u.FullName,
		u.Status,
		u.CredentialID,
		u.Version,
		createdAt,
	).Scan(&u.ID, &u.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create user: %w", err)
	}

	return nil
}

func (r *userRepository) GetByID(ctx context.Context, id string) (*user.User, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, brand_id, email, full_name, status, credential_id, version, created_at
		FROM identity.users
		WHERE id = $1::uuid
	`

	var u user.User
	var idUUID, tenantUUID, brandUUID string
	var credentialUUID *string // nullable until a credential is linked
	err := db.QueryRow(ctx, query, id).Scan(
		&idUUID,
		&tenantUUID,
		&brandUUID,
		&u.Email,
		&u.FullName,
		&u.Status,
		&credentialUUID,
		&u.Version,
		&u.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get user by ID: %w", err)
	}
	u.ID = idUUID
	u.TenantID = tenantUUID
	u.BrandID = brandUUID
	if credentialUUID != nil {
		u.CredentialID = *credentialUUID
	}

	return &u, nil
}

func (r *userRepository) GetByEmail(ctx context.Context, tenantID, email string) (*user.User, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, brand_id, email, full_name, status, credential_id, version, created_at
		FROM identity.users
		WHERE tenant_id = $1::uuid AND LOWER(email) = LOWER($2)
	`

	var u user.User
	var idUUID, tenantUUID, brandUUID string
	var credentialUUID *string // nullable until a credential is linked
	err := db.QueryRow(ctx, query, tenantID, email).Scan(
		&idUUID,
		&tenantUUID,
		&brandUUID,
		&u.Email,
		&u.FullName,
		&u.Status,
		&credentialUUID,
		&u.Version,
		&u.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}
	u.ID = idUUID
	u.TenantID = tenantUUID
	u.BrandID = brandUUID
	if credentialUUID != nil {
		u.CredentialID = *credentialUUID
	}

	return &u, nil
}

func (r *userRepository) Update(ctx context.Context, u *user.User) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := u.Version
	newVersion := currentVersion + 1

	query := `
		UPDATE identity.users
		SET email = $1, full_name = $2, status = $3, credential_id = NULLIF($4, '')::uuid, version = $5
		WHERE id = $6::uuid AND version = $7
	`

	cmd, err := db.Exec(ctx, query,
		u.Email,
		u.FullName,
		u.Status,
		u.CredentialID,
		newVersion,
		u.ID,
		currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update user: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	u.Version = newVersion
	return nil
}

// ServiceAccountRepository Postgres Implementation
type serviceAccountRepository struct {
	pool *pgxpool.Pool
}

func NewServiceAccountRepository(pool *pgxpool.Pool) user.ServiceAccountRepository {
	return &serviceAccountRepository{pool: pool}
}

func (r *serviceAccountRepository) Create(ctx context.Context, sa *user.ServiceAccount) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := sa.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if sa.Status == "" {
		sa.Status = "Active"
	}
	if sa.Version == 0 {
		sa.Version = 1
	}

	query := `
		INSERT INTO identity.service_accounts (id, tenant_id, brand_id, technical_name, description, status, version, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4, $5, $6, $7, $8)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		sa.ID,
		sa.TenantID,
		sa.BrandID,
		sa.TechnicalName,
		sa.Description,
		sa.Status,
		sa.Version,
		createdAt,
	).Scan(&sa.ID, &sa.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create service account: %w", err)
	}

	return nil
}

func (r *serviceAccountRepository) GetByID(ctx context.Context, id string) (*user.ServiceAccount, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, brand_id, technical_name, description, status, version, created_at
		FROM identity.service_accounts
		WHERE id = $1::uuid
	`

	var sa user.ServiceAccount
	var idUUID, tenantUUID, brandUUID string
	err := db.QueryRow(ctx, query, id).Scan(
		&idUUID,
		&tenantUUID,
		&brandUUID,
		&sa.TechnicalName,
		&sa.Description,
		&sa.Status,
		&sa.Version,
		&sa.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get service account by ID: %w", err)
	}
	sa.ID = idUUID
	sa.TenantID = tenantUUID
	sa.BrandID = brandUUID

	return &sa, nil
}

func (r *serviceAccountRepository) GetByName(ctx context.Context, tenantID, name string) (*user.ServiceAccount, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, brand_id, technical_name, description, status, version, created_at
		FROM identity.service_accounts
		WHERE tenant_id = $1::uuid AND LOWER(technical_name) = LOWER($2)
	`

	var sa user.ServiceAccount
	var idUUID, tenantUUID, brandUUID string
	err := db.QueryRow(ctx, query, tenantID, name).Scan(
		&idUUID,
		&tenantUUID,
		&brandUUID,
		&sa.TechnicalName,
		&sa.Description,
		&sa.Status,
		&sa.Version,
		&sa.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get service account by name: %w", err)
	}
	sa.ID = idUUID
	sa.TenantID = tenantUUID
	sa.BrandID = brandUUID

	return &sa, nil
}

func (r *serviceAccountRepository) Update(ctx context.Context, sa *user.ServiceAccount) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := sa.Version
	newVersion := currentVersion + 1

	query := `
		UPDATE identity.service_accounts
		SET technical_name = $1, description = $2, status = $3, version = $4
		WHERE id = $5::uuid AND version = $6
	`

	cmd, err := db.Exec(ctx, query,
		sa.TechnicalName,
		sa.Description,
		sa.Status,
		newVersion,
		sa.ID,
		currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update service account: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	sa.Version = newVersion
	return nil
}

func (r *serviceAccountRepository) IssueKey(ctx context.Context, key *user.APIKey) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := key.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if key.Status == "" {
		key.Status = "Active"
	}

	query := `
		INSERT INTO identity.api_keys (id, service_account_id, token_prefix, token_hash, expires_at, status, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6, $7)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		key.ID,
		key.ServiceAccountID,
		key.TokenPrefix,
		key.TokenHash,
		key.ExpiresAt,
		key.Status,
		createdAt,
	).Scan(&key.ID, &key.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to issue api key: %w", err)
	}

	return nil
}

func (r *serviceAccountRepository) GetKeyByHash(ctx context.Context, hash string) (*user.APIKey, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, service_account_id, token_prefix, token_hash, expires_at, status, created_at
		FROM identity.api_keys
		WHERE token_hash = $1
	`

	var key user.APIKey
	var idUUID, saUUID string
	err := db.QueryRow(ctx, query, hash).Scan(
		&idUUID,
		&saUUID,
		&key.TokenPrefix,
		&key.TokenHash,
		&key.ExpiresAt,
		&key.Status,
		&key.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get api key by hash: %w", err)
	}
	key.ID = idUUID
	key.ServiceAccountID = saUUID

	return &key, nil
}

func (r *serviceAccountRepository) GetKeyByPrefix(ctx context.Context, prefix string) (*user.APIKey, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, service_account_id, token_prefix, token_hash, expires_at, status, created_at
		FROM identity.api_keys
		WHERE token_prefix = $1
	`

	var key user.APIKey
	var idUUID, saUUID string
	err := db.QueryRow(ctx, query, prefix).Scan(
		&idUUID,
		&saUUID,
		&key.TokenPrefix,
		&key.TokenHash,
		&key.ExpiresAt,
		&key.Status,
		&key.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get api key by prefix: %w", err)
	}
	key.ID = idUUID
	key.ServiceAccountID = saUUID

	return &key, nil
}

func (r *serviceAccountRepository) UpdateKey(ctx context.Context, key *user.APIKey) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		UPDATE identity.api_keys
		SET status = $1
		WHERE id = $2::uuid
	`

	_, err := db.Exec(ctx, query, key.Status, key.ID)
	if err != nil {
		return fmt.Errorf("failed to update api key: %w", err)
	}

	return nil
}

func (r *serviceAccountRepository) RegisterClient(ctx context.Context, client *user.ClientCredential) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := client.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if client.Version == 0 {
		client.Version = 1
	}

	query := `
		INSERT INTO identity.client_credentials (id, service_account_id, client_id, client_secret_hash, redirect_uris, allowed_scopes, version, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6, $7, $8)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		client.ID,
		client.ServiceAccountID,
		client.ClientID,
		client.ClientSecretHash,
		client.RedirectURIs,
		client.AllowedScopes,
		client.Version,
		createdAt,
	).Scan(&client.ID, &client.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to register client credential: %w", err)
	}

	return nil
}

func (r *serviceAccountRepository) GetClientByID(ctx context.Context, clientID string) (*user.ClientCredential, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, service_account_id, client_id, client_secret_hash, redirect_uris, allowed_scopes, version, created_at
		FROM identity.client_credentials
		WHERE client_id = $1
	`

	var cc user.ClientCredential
	var idUUID, saUUID string
	err := db.QueryRow(ctx, query, clientID).Scan(
		&idUUID,
		&saUUID,
		&cc.ClientID,
		&cc.ClientSecretHash,
		&cc.RedirectURIs,
		&cc.AllowedScopes,
		&cc.Version,
		&cc.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get client credential by client_id: %w", err)
	}
	cc.ID = idUUID
	cc.ServiceAccountID = saUUID

	return &cc, nil
}

func (r *serviceAccountRepository) UpdateClient(ctx context.Context, client *user.ClientCredential) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := client.Version
	newVersion := currentVersion + 1

	query := `
		UPDATE identity.client_credentials
		SET client_secret_hash = $1, redirect_uris = $2, allowed_scopes = $3, version = $4
		WHERE id = $5::uuid AND version = $6
	`

	cmd, err := db.Exec(ctx, query,
		client.ClientSecretHash,
		client.RedirectURIs,
		client.AllowedScopes,
		newVersion,
		client.ID,
		currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update client credential: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	client.Version = newVersion
	return nil
}
