package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

type productRepository struct {
	pool *pgxpool.Pool
}

func NewProductRepository(pool *pgxpool.Pool) product.ProductRepository {
	return &productRepository{pool: pool}
}

// productColumns is the canonical SELECT list. Nullable text columns are
// COALESCEd to the empty string so they scan into plain Go strings; effective_to and the
// carrier mapping timestamps stay nullable (the domain fields are *time.Time).
// sellable is the generated column from migration 000004 (issue #226).
const productColumns = `
	product_id, tenant_id, brand_id, COALESCE(country_code,''), COALESCE(jurisdiction_code,''),
	product_name, product_type, charging_model, charge_structure,
	currency_code, COALESCE(tax_category,''), status, COALESCE(catalog_version_id,''), COALESCE(policy_version_id,''),
	effective_from, effective_to, COALESCE(trace_id,''), COALESCE(correlation_id,''), COALESCE(evidence_id,''),
	created_at, updated_at,
	COALESCE(internal_sku,''), COALESCE(carrier_code,''), COALESCE(billing_code,''), carrier_mapping_state,
	COALESCE(carrier_proof_ref,''), carrier_proof_recorded_at, COALESCE(carrier_proof_recorded_by,''),
	mapping_verified_at, COALESCE(mapping_verified_by,''),
	e2e_test_result, COALESCE(e2e_test_ref,''), e2e_test_recorded_at, COALESCE(e2e_test_recorded_by,''),
	COALESCE(commercial_approval_ref,''), commercially_approved_at, COALESCE(commercially_approved_by,''),
	sellable`

// scanProduct reads one productColumns row.
func scanProduct(row pgx.Row) (*product.Product, error) {
	var p product.Product
	var sellable bool
	m := &p.Mapping
	if err := row.Scan(
		&p.ProductID, &p.TenantID, &p.BrandID, &p.CountryCode, &p.JurisdictionCode,
		&p.ProductName, &p.ProductType, &p.ChargingModel, &p.ChargeStructure,
		&p.CurrencyCode, &p.TaxCategory, &p.Status, &p.CatalogVersionID, &p.PolicyVersionID,
		&p.EffectiveFrom, &p.EffectiveTo, &p.TraceID, &p.CorrelationID, &p.EvidenceID,
		&p.CreatedAt, &p.UpdatedAt,
		&m.InternalSKU, &m.CarrierCode, &m.BillingCode, &m.State,
		&m.CarrierProofRef, &m.CarrierProofRecordedAt, &m.CarrierProofRecordedBy,
		&m.VerifiedAt, &m.VerifiedBy,
		&m.EndToEndResult, &m.EndToEndRef, &m.EndToEndRecordedAt, &m.EndToEndRecordedBy,
		&m.CommercialApprovalRef, &m.CommercialApprovedAt, &m.CommercialApprovedBy,
		&sellable,
	); err != nil {
		return nil, err
	}
	m.StoredSellable = &sellable
	return &p, nil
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

	// carrier_mapping_state is not written: every new product takes the column
	// default, UNMAPPED (issue #226). Mapping facts are recorded afterwards with
	// UpdateCarrierMapping only.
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
		) RETURNING product_id, created_at, updated_at, carrier_mapping_state, e2e_test_result, sellable
	`
	var sellable bool
	if err := db.QueryRow(ctx, query,
		p.ProductID, p.TenantID, p.BrandID, p.CountryCode, p.JurisdictionCode,
		p.ProductName, p.ProductType, p.ChargingModel, p.ChargeStructure,
		p.CurrencyCode, p.TaxCategory, p.Status, p.CatalogVersionID, p.PolicyVersionID,
		p.EffectiveFrom, p.TraceID, p.CorrelationID, p.EvidenceID, p.CreatedAt, p.UpdatedAt,
	).Scan(&p.ProductID, &p.CreatedAt, &p.UpdatedAt, &p.Mapping.State, &p.Mapping.EndToEndResult, &sellable); err != nil {
		return err
	}
	p.Mapping.StoredSellable = &sellable
	return nil
}

func (r *productRepository) GetByID(ctx context.Context, tenantID, productID string) (*product.Product, error) {
	return r.get(ctx, tenantID, productID, "")
}

func (r *productRepository) GetByIDForUpdate(ctx context.Context, tenantID, productID string) (*product.Product, error) {
	return r.get(ctx, tenantID, productID, " FOR UPDATE")
}

func (r *productRepository) get(ctx context.Context, tenantID, productID, lock string) (*product.Product, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + productColumns + `
		FROM catalogue.products
		WHERE product_id=$1::uuid AND tenant_id=$2::uuid` + lock
	p, err := scanProduct(db.QueryRow(ctx, query, productID, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("product get: %w", err)
	}
	return p, nil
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

// UpdateCarrierMapping writes the carrier mapping columns only. sellable is
// generated, so it is read back, never written.
func (r *productRepository) UpdateCarrierMapping(ctx context.Context, p *product.Product) error {
	db := GetQueryer(ctx, r.pool)
	p.UpdatedAt = time.Now().UTC()
	m := p.Mapping
	query := `
		UPDATE catalogue.products
		SET internal_sku=NULLIF($1,''), carrier_code=NULLIF($2,''), billing_code=NULLIF($3,''),
		    carrier_mapping_state=$4,
		    carrier_proof_ref=NULLIF($5,''), carrier_proof_recorded_at=$6, carrier_proof_recorded_by=NULLIF($7,''),
		    mapping_verified_at=$8, mapping_verified_by=NULLIF($9,''),
		    e2e_test_result=$10, e2e_test_ref=NULLIF($11,''), e2e_test_recorded_at=$12, e2e_test_recorded_by=NULLIF($13,''),
		    commercial_approval_ref=NULLIF($14,''), commercially_approved_at=$15, commercially_approved_by=NULLIF($16,''),
		    updated_at=$17
		WHERE product_id=$18::uuid AND tenant_id=$19::uuid
		RETURNING sellable
	`
	var sellable bool
	err := db.QueryRow(ctx, query,
		m.InternalSKU, m.CarrierCode, m.BillingCode, m.State,
		m.CarrierProofRef, m.CarrierProofRecordedAt, m.CarrierProofRecordedBy,
		m.VerifiedAt, m.VerifiedBy,
		m.EndToEndResult, m.EndToEndRef, m.EndToEndRecordedAt, m.EndToEndRecordedBy,
		m.CommercialApprovalRef, m.CommercialApprovedAt, m.CommercialApprovedBy,
		p.UpdatedAt, p.ProductID, p.TenantID,
	).Scan(&sellable)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("product not found or tenant mismatch")
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch {
			case pgErr.Code == "23505" && pgErr.ConstraintName == "uq_products_internal_sku":
				return product.ErrDuplicateInternalSKU
			case pgErr.Code == "23514" || pgErr.Code == "P0001":
				// A CHECK constraint or one of the 000004 triggers.
				return fmt.Errorf("%w: %s", product.ErrMappingRejected, pgErr.Message)
			}
		}
		return fmt.Errorf("product carrier mapping update: %w", err)
	}
	p.Mapping.StoredSellable = &sellable
	return nil
}

func (r *productRepository) List(ctx context.Context, tenantID, brandID, status string, limit, offset int) ([]*product.Product, error) {
	db := GetQueryer(ctx, r.pool)
	query := `SELECT ` + productColumns + `
		FROM catalogue.products
		WHERE tenant_id=$1::uuid
		  AND ($2 = '' OR brand_id=$2::uuid)
		  AND ($3 = '' OR status=$3)
		ORDER BY created_at DESC
		LIMIT $4 OFFSET $5`
	rows, err := db.Query(ctx, query, tenantID, brandID, status, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("product list: %w", err)
	}
	defer rows.Close()

	var products []*product.Product
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, fmt.Errorf("product list scan: %w", err)
		}
		products = append(products, p)
	}
	return products, rows.Err()
}
