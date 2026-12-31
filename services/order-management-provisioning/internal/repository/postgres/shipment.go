package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/shipment"
)

type shipmentRepository struct{ pool *pgxpool.Pool }

// NewShipmentRepository keeps the SIM cards sent to customers (migration 000019).
func NewShipmentRepository(pool *pgxpool.Pool) shipment.Repository {
	return &shipmentRepository{pool: pool}
}

const shipmentColumns = `shipment_id::text, tenant_id::text, brand_id::text, request_key, customer_id::text, address_id::text, area,
	reason, check_id::text, check_method, COALESCE(sim_id::text, ''), iccid, courier, tracking_number, note, status, sent_at,
	finished_at, country_code, version, created_at, created_by, updated_by, correlation_id, evidence_id`

func scanShipment(row pgx.Row) (*shipment.Shipment, error) {
	var s shipment.Shipment
	err := row.Scan(&s.ID, &s.TenantID, &s.BrandID, &s.RequestKey, &s.CustomerID, &s.AddressID, &s.Area, &s.Reason, &s.CheckID,
		&s.CheckMethod, &s.SIMID, &s.ICCID, &s.Courier, &s.Tracking, &s.Note, &s.Status, &s.SentAt, &s.FinishedAt, &s.Country,
		&s.Version, &s.CreatedAt, &s.CreatedBy, &s.UpdatedBy, &s.CorrelationID, &s.EvidenceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, shipment.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read SIM shipment: %w", err)
	}
	return &s, nil
}

func (r *shipmentRepository) Create(ctx context.Context, s *shipment.Shipment) (*shipment.Shipment, bool, error) {
	db := GetQueryer(ctx, r.pool)
	tag, err := db.Exec(ctx, `INSERT INTO ordering.sim_shipments (shipment_id, tenant_id, brand_id, request_key, customer_id, address_id,
			area, reason, check_id, check_method, country_code, created_by, updated_by, correlation_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid, $6::uuid, $7, $8, $9::uuid, $10, $11, $12, $12, $13)
		ON CONFLICT (tenant_id, request_key) DO NOTHING`,
		s.ID, s.TenantID, s.BrandID, s.RequestKey, s.CustomerID, s.AddressID, s.Area, s.Reason, s.CheckID, s.CheckMethod, s.Country,
		s.CreatedBy, s.CorrelationID)
	if err != nil {
		return nil, false, fmt.Errorf("store SIM shipment: %w", err)
	}
	stored, err := scanShipment(db.QueryRow(ctx, `SELECT `+shipmentColumns+` FROM ordering.sim_shipments
		WHERE tenant_id = $1::uuid AND request_key = $2`, s.TenantID, s.RequestKey))
	if err != nil {
		return nil, false, err
	}
	if tag.RowsAffected() == 1 {
		*s = *stored
	}
	return stored, tag.RowsAffected() == 1, nil
}

func (r *shipmentRepository) Get(ctx context.Context, tenantID, brandID, id string, lock bool) (*shipment.Shipment, error) {
	q := `SELECT ` + shipmentColumns + ` FROM ordering.sim_shipments
		WHERE tenant_id = $1::uuid AND shipment_id = $2::uuid AND ($3 = '' OR brand_id = NULLIF($3, '')::uuid)`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanShipment(GetQueryer(ctx, r.pool).QueryRow(ctx, q, tenantID, id, brandID))
}

func (r *shipmentRepository) Save(ctx context.Context, s *shipment.Shipment) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE ordering.sim_shipments
		SET status = $4, sim_id = NULLIF($5, '')::uuid, iccid = $6, courier = $7, tracking_number = $8, note = $9, sent_at = $10,
		    finished_at = $11, updated_by = $12, evidence_id = $13, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND shipment_id = $2::uuid AND version = $3
		RETURNING version`, s.TenantID, s.ID, s.Version, s.Status, s.SIMID, s.ICCID, s.Courier, s.Tracking, s.Note, s.SentAt,
		s.FinishedAt, s.UpdatedBy, s.EvidenceID).Scan(&s.Version)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return shipment.ErrStale
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return fmt.Errorf("%w: this SIM is already in another parcel", shipment.ErrConflict)
	case err != nil:
		return fmt.Errorf("save SIM shipment: %w", err)
	}
	return nil
}

func (r *shipmentRepository) list(ctx context.Context, where string, args ...any) ([]shipment.Shipment, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+shipmentColumns+` FROM ordering.sim_shipments
		WHERE tenant_id = $1::uuid AND `+where, append(args, shipment.Shown)...)
	if err != nil {
		return nil, fmt.Errorf("list SIM shipments: %w", err)
	}
	defer rows.Close()
	out := []shipment.Shipment{}
	for rows.Next() {
		s, err := scanShipment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func (r *shipmentRepository) ListByCustomer(ctx context.Context, tenantID, customerID string) ([]shipment.Shipment, error) {
	return r.list(ctx, `customer_id = $2::uuid ORDER BY created_at DESC LIMIT $3`, tenantID, customerID)
}

func (r *shipmentRepository) List(ctx context.Context, tenantID, brandID, status string) ([]shipment.Shipment, error) {
	order := `updated_at DESC`
	if status == shipment.ToPack || status == shipment.Sent {
		order = `created_at`
	}
	return r.list(ctx, `brand_id = $2::uuid AND status = $3 ORDER BY `+order+`, shipment_id LIMIT $4`, tenantID, brandID, status)
}

func (r *shipmentRepository) MayTake(ctx context.Context, tenantID, simID, customerID string) (ok bool, err error) {
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ordering.sim_records
		WHERE tenant_id = $1::uuid AND sim_id = $2::uuid AND deleted_at IS NULL AND provider_verification = 'VERIFIED'
		  AND ((status = 'INVENTORY' AND assigned_customer_id IS NULL)
		       OR (status = 'ASSIGNED' AND assigned_customer_id = $3::uuid)))`, tenantID, simID, customerID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("read the SIM of a shipment: %w", err)
	}
	return ok, nil
}
