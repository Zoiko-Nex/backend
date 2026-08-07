package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/tenant"
)

var ErrConcurrencyConflict = errors.New("concurrency conflict: entity version mismatch")

type tenantRepository struct {
	pool *pgxpool.Pool
}

func NewTenantRepository(pool *pgxpool.Pool) tenant.TenantRepository {
	return &tenantRepository{pool: pool}
}

func (r *tenantRepository) Create(ctx context.Context, t *tenant.Tenant) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := t.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	updatedAt := t.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	if t.Status == "" {
		t.Status = "Provisioned"
	}
	if t.Version == 0 {
		t.Version = 1
	}

	queryTenant := `
		INSERT INTO tenancy.tenants (id, name, domain_suffix, status, version, created_at, updated_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2, $3, $4, $5, $6, $7)
		RETURNING id, created_at, updated_at
	`

	err := db.QueryRow(ctx, queryTenant,
		t.ID,
		t.Name,
		t.DomainSuffix,
		t.Status,
		t.Version,
		createdAt,
		updatedAt,
	).Scan(&t.ID, &t.CreatedAt, &t.UpdatedAt)

	if err != nil {
		return fmt.Errorf("failed to create tenant: %w", err)
	}

	for i := range t.Brands {
		b := &t.Brands[i]
		brandCreatedAt := b.CreatedAt
		if brandCreatedAt.IsZero() {
			brandCreatedAt = time.Now().UTC()
		}

		queryBrand := `
			INSERT INTO tenancy.brands (id, tenant_id, name, code_name, created_at)
			VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5)
			RETURNING id, created_at
		`
		err = db.QueryRow(ctx, queryBrand,
			b.ID,
			t.ID,
			b.Name,
			b.CodeName,
			brandCreatedAt,
		).Scan(&b.ID, &b.CreatedAt)

		if err != nil {
			return fmt.Errorf("failed to create brand %q: %w", b.CodeName, err)
		}
	}

	return nil
}

func (r *tenantRepository) CreateBrand(ctx context.Context, tenantID string, b *tenant.Brand) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := b.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	query := `
		INSERT INTO tenancy.brands (id, tenant_id, name, code_name, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5)
		RETURNING id, created_at
	`
	err := db.QueryRow(ctx, query, b.ID, tenantID, b.Name, b.CodeName, createdAt).Scan(&b.ID, &b.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return tenant.ErrBrandCodeExists
		}
		return fmt.Errorf("failed to create brand %q: %w", b.CodeName, err)
	}
	return nil
}

func (r *tenantRepository) ListBrands(ctx context.Context, tenantID string) ([]tenant.Brand, error) {
	db := GetQueryer(ctx, r.pool)

	rows, err := db.Query(ctx, `
		SELECT id, name, code_name, created_at
		FROM tenancy.brands
		WHERE tenant_id = $1::uuid
		ORDER BY created_at
	`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list brands: %w", err)
	}
	defer rows.Close()

	var brands []tenant.Brand
	for rows.Next() {
		var b tenant.Brand
		var idUUID string
		if err := rows.Scan(&idUUID, &b.Name, &b.CodeName, &b.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan brand row: %w", err)
		}
		b.ID = idUUID
		brands = append(brands, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during brand row iteration: %w", err)
	}
	return brands, nil
}

func (r *tenantRepository) GetByID(ctx context.Context, id string) (*tenant.Tenant, error) {
	db := GetQueryer(ctx, r.pool)

	queryTenant := `
		SELECT id, name, domain_suffix, status, version, created_at, updated_at
		FROM tenancy.tenants
		WHERE id = $1::uuid
	`

	var t tenant.Tenant
	var idUUID string
	err := db.QueryRow(ctx, queryTenant, id).Scan(
		&idUUID,
		&t.Name,
		&t.DomainSuffix,
		&t.Status,
		&t.Version,
		&t.CreatedAt,
		&t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get tenant by ID: %w", err)
	}
	t.ID = idUUID

	brands, err := r.getBrandsForTenant(ctx, db, t.ID)
	if err != nil {
		return nil, err
	}
	t.Brands = brands

	return &t, nil
}

func (r *tenantRepository) GetByDomain(ctx context.Context, domain string) (*tenant.Tenant, error) {
	db := GetQueryer(ctx, r.pool)

	queryTenant := `
		SELECT id, name, domain_suffix, status, version, created_at, updated_at
		FROM tenancy.tenants
		WHERE LOWER(domain_suffix) = LOWER($1)
	`

	var t tenant.Tenant
	var idUUID string
	err := db.QueryRow(ctx, queryTenant, domain).Scan(
		&idUUID,
		&t.Name,
		&t.DomainSuffix,
		&t.Status,
		&t.Version,
		&t.CreatedAt,
		&t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get tenant by domain: %w", err)
	}
	t.ID = idUUID

	brands, err := r.getBrandsForTenant(ctx, db, t.ID)
	if err != nil {
		return nil, err
	}
	t.Brands = brands

	return &t, nil
}

func (r *tenantRepository) Update(ctx context.Context, t *tenant.Tenant) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := t.Version
	newVersion := currentVersion + 1
	updatedAt := time.Now().UTC()

	queryTenant := `
		UPDATE tenancy.tenants
		SET name = $1, domain_suffix = $2, status = $3, version = $4, updated_at = $5
		WHERE id = $6::uuid AND version = $7
	`

	cmd, err := db.Exec(ctx, queryTenant,
		t.Name,
		t.DomainSuffix,
		t.Status,
		newVersion,
		updatedAt,
		t.ID,
		currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	// Delete and recreate brands to synchronize
	deleteBrands := `DELETE FROM tenancy.brands WHERE tenant_id = $1::uuid`
	_, err = db.Exec(ctx, deleteBrands, t.ID)
	if err != nil {
		return fmt.Errorf("failed to clean brands during update: %w", err)
	}

	for i := range t.Brands {
		b := &t.Brands[i]
		brandCreatedAt := b.CreatedAt
		if brandCreatedAt.IsZero() {
			brandCreatedAt = time.Now().UTC()
		}

		queryBrand := `
			INSERT INTO tenancy.brands (id, tenant_id, name, code_name, created_at)
			VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5)
			RETURNING id, created_at
		`
		err = db.QueryRow(ctx, queryBrand,
			b.ID,
			t.ID,
			b.Name,
			b.CodeName,
			brandCreatedAt,
		).Scan(&b.ID, &b.CreatedAt)

		if err != nil {
			return fmt.Errorf("failed to insert brand %q during update: %w", b.CodeName, err)
		}
	}

	t.Version = newVersion
	t.UpdatedAt = updatedAt
	return nil
}

func (r *tenantRepository) List(ctx context.Context) ([]tenant.Tenant, error) {
	db := GetQueryer(ctx, r.pool)

	queryTenants := `
		SELECT id, name, domain_suffix, status, version, created_at, updated_at
		FROM tenancy.tenants
		ORDER BY created_at DESC
	`

	rows, err := db.Query(ctx, queryTenants)
	if err != nil {
		return nil, fmt.Errorf("failed to list tenants: %w", err)
	}
	defer rows.Close()

	var tenants []tenant.Tenant
	for rows.Next() {
		var t tenant.Tenant
		var idUUID string
		if err := rows.Scan(&idUUID, &t.Name, &t.DomainSuffix, &t.Status, &t.Version, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan tenant row: %w", err)
		}
		t.ID = idUUID
		tenants = append(tenants, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during tenants row iteration: %w", err)
	}

	for i := range tenants {
		brands, err := r.getBrandsForTenant(ctx, db, tenants[i].ID)
		if err != nil {
			return nil, err
		}
		tenants[i].Brands = brands
	}

	return tenants, nil
}

func (r *tenantRepository) getBrandsForTenant(ctx context.Context, db Queryer, tenantID string) ([]tenant.Brand, error) {
	queryBrands := `
		SELECT id, name, code_name, created_at
		FROM tenancy.brands
		WHERE tenant_id = $1::uuid
	`

	rows, err := db.Query(ctx, queryBrands, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to query brands: %w", err)
	}
	defer rows.Close()

	var brands []tenant.Brand
	for rows.Next() {
		var b tenant.Brand
		var brandIDUUID string
		err := rows.Scan(
			&brandIDUUID,
			&b.Name,
			&b.CodeName,
			&b.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan brand row: %w", err)
		}
		b.ID = brandIDUUID
		brands = append(brands, b)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during brands row iteration: %w", err)
	}

	return brands, nil
}
