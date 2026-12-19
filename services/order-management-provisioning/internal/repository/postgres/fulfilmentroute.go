package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/fulfilmentroute"
)

type fulfilmentRouteRepository struct {
	pool *pgxpool.Pool
}

// NewFulfilmentRouteRepository reads the product fulfilment routing policy
// (migration 000006). It is read-only: routes are registered per environment
// through governed configuration changes, not through this service's API.
func NewFulfilmentRouteRepository(pool *pgxpool.Pool) fulfilmentroute.Repository {
	return &fulfilmentRouteRepository{pool: pool}
}

func (r *fulfilmentRouteRepository) IsEnrolled(ctx context.Context, tenantID, brandID string) (bool, error) {
	if tenantID == "" || brandID == "" {
		return false, nil
	}
	db := GetQueryer(ctx, r.pool)
	var enrolled bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM ordering.fulfilment_routing_enrolments
			WHERE tenant_id=$1::uuid AND brand_id=$2::uuid
			  AND status='ENFORCED' AND deleted_at IS NULL
		)
	`, tenantID, brandID).Scan(&enrolled)
	if err != nil {
		return false, fmt.Errorf("routing enrolment lookup: %w", err)
	}
	return enrolled, nil
}

func (r *fulfilmentRouteRepository) GetActive(ctx context.Context, tenantID, brandID, productID string) (*fulfilmentroute.Policy, error) {
	db := GetQueryer(ctx, r.pool)
	var p fulfilmentroute.Policy
	err := db.QueryRow(ctx, `
		SELECT route_policy_id, tenant_id, brand_id, product_id,
		       fulfilment_route, supplier_code, manual_task_type, status, version,
		       plan_reference, billing_reference
		FROM ordering.product_fulfilment_routes
		WHERE tenant_id=$1::uuid AND brand_id=$2::uuid AND product_id=$3::uuid
		  AND status='ACTIVE' AND deleted_at IS NULL
	`, tenantID, brandID, productID).Scan(
		&p.PolicyID, &p.TenantID, &p.BrandID, &p.ProductID,
		&p.FulfilmentRoute, &p.SupplierCode, &p.ManualTaskType, &p.Status, &p.Version,
		&p.PlanReference, &p.BillingReference,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("product route lookup: %w", err)
	}
	return &p, nil
}
