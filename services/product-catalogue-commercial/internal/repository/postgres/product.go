package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

type productRepository struct {
	pool *pgxpool.Pool
}

func NewProductRepository(pool *pgxpool.Pool) product.ProductRepository {
	return &productRepository{pool: pool}
}

func (r *productRepository) Create(ctx context.Context, p *product.Product) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}

	query := `
		INSERT INTO catalogue.products (
			product_id, tenant_id, brand_id, country_code, jurisdiction_code,
			product_name, product_type, charging_model, charge_structure,
			currency_code, tax_category, status, catalog_version_id, policy_version_id,
			effective_from, trace_id, correlation_id, evidence_id, created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12, $13, $14,
			$15, $16, $17, $18, $19, $20
		) RETURNING product_id, created_at, updated_at
	`
	return db.QueryRow(ctx, query,
		p.ProductID, p.TenantID, p.BrandID, p.CountryCode, p.JurisdictionCode,
		p.ProductName, p.ProductType, p.ChargingModel, p.ChargeStructure,
		p.CurrencyCode, p.TaxCategory, p.Status, p.CatalogVersionID, p.PolicyVersionID,
		p.EffectiveFrom, p.TraceID, p.CorrelationID, p.EvidenceID, p.CreatedAt, p.UpdatedAt,
	).Scan(&p.ProductID, &p.CreatedAt, &p.UpdatedAt)
}

func (r *productRepository) GetByID(ctx context.Context, tenantID, productID string) (*product.Product, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT product_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       product_name, product_type, charging_model, charge_structure,
		       currency_code, tax_category, status, catalog_version_id, policy_version_id,
		       effective_from, effective_to, trace_id, correlation_id, evidence_id,
		       created_at, updated_at
		FROM catalogue.products
		WHERE product_id=$1::uuid AND tenant_id=$2::uuid
	`
	var p product.Product
	err := db.QueryRow(ctx, query, productID, tenantID).Scan(
		&p.ProductID, &p.TenantID, &p.BrandID, &p.CountryCode, &p.JurisdictionCode,
		&p.ProductName, &p.ProductType, &p.ChargingModel, &p.ChargeStructure,
		&p.CurrencyCode, &p.TaxCategory, &p.Status, &p.CatalogVersionID, &p.PolicyVersionID,
		&p.EffectiveFrom, &p.EffectiveTo, &p.TraceID, &p.CorrelationID, &p.EvidenceID,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("product get: %w", err)
	}
	return &p, nil
}

func (r *productRepository) Update(ctx context.Context, p *product.Product) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE catalogue.products
		SET status=$1, product_name=$2, charging_model=$3, charge_structure=$4,
		    tax_category=$5, policy_version_id=$6, updated_at=$7
		WHERE product_id=$8::uuid AND tenant_id=$9::uuid
	`
	cmd, err := db.Exec(ctx, query,
		p.Status, p.ProductName, p.ChargingModel, p.ChargeStructure,
		p.TaxCategory, p.PolicyVersionID, p.UpdatedAt,
		p.ProductID, p.TenantID,
	)
	if err != nil {
		return fmt.Errorf("product update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("product not found or tenant mismatch")
	}
	return nil
}

func (r *productRepository) List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]*product.Product, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT product_id, tenant_id, brand_id, country_code, jurisdiction_code,
		       product_name, product_type, charging_model, charge_structure,
		       currency_code, tax_category, status, catalog_version_id, policy_version_id,
		       effective_from, effective_to, trace_id, correlation_id, evidence_id,
		       created_at, updated_at
		FROM catalogue.products
		WHERE tenant_id=$1::uuid
		  AND ($2 = '' OR brand_id=$2::uuid)
		  AND ($3 = '' OR status=$3)
		ORDER BY created_at DESC
		LIMIT $4 OFFSET $5
	`
	rows, err := db.Query(ctx, query, tenantID, brandID, status, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("product list: %w", err)
	}
	defer rows.Close()

	var products []*product.Product
	for rows.Next() {
		var p product.Product
		if err := rows.Scan(
			&p.ProductID, &p.TenantID, &p.BrandID, &p.CountryCode, &p.JurisdictionCode,
			&p.ProductName, &p.ProductType, &p.ChargingModel, &p.ChargeStructure,
			&p.CurrencyCode, &p.TaxCategory, &p.Status, &p.CatalogVersionID, &p.PolicyVersionID,
			&p.EffectiveFrom, &p.EffectiveTo, &p.TraceID, &p.CorrelationID, &p.EvidenceID,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("product list scan: %w", err)
		}
		products = append(products, &p)
	}
	return products, rows.Err()
}
