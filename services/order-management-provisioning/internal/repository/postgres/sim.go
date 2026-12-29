package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/order-management-provisioning/internal/domain/sim"
)

type simRepository struct {
	pool *pgxpool.Pool
}

func NewSIMRepository(pool *pgxpool.Pool) sim.SIMRepository {
	return &simRepository{pool: pool}
}

func (r *simRepository) Create(ctx context.Context, s *sim.SIMRecord) error {
	db := GetQueryer(ctx, r.pool)
	now := time.Now().UTC()
	if s.CreatedAt.IsZero() {
		s.CreatedAt = now
	}
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = now
	}

	query := `
		INSERT INTO ordering.sim_records (
			sim_id, tenant_id, brand_id, iccid, eid, imsi, msisdn,
			sim_type, status,
			assigned_customer_id, assigned_account_id, assigned_subscriber_id,
			provisioning_id, order_id,
			jurisdiction_code, correlation_id, trace_id,
			created_at, updated_at
		) VALUES (
			COALESCE(NULLIF($1,'')::uuid, gen_random_uuid()), $2::uuid, $3::uuid,
			$4, $5, $6, $7,
			$8, $9,
			NULLIF($10,'')::uuid, NULLIF($11,'')::uuid, NULLIF($12,'')::uuid,
			NULLIF($13,'')::uuid, NULLIF($14,'')::uuid,
			$15, $16, $17,
			$18, $19
		) RETURNING sim_id, created_at, updated_at
	`
	err := db.QueryRow(ctx, query,
		s.SIMID, s.TenantID, s.BrandID,
		s.ICCID, s.EID, s.IMSI, s.MSISDN,
		s.SIMType, s.Status,
		s.AssignedCustomerID, s.AssignedAccountID, s.AssignedSubscriberID,
		s.ProvisioningID, s.OrderID,
		s.JurisdictionCode, s.CorrelationID, s.TraceID,
		s.CreatedAt, s.UpdatedAt,
	).Scan(&s.SIMID, &s.CreatedAt, &s.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		(pgErr.ConstraintName == "uq_sim_records_iccid_global" || pgErr.ConstraintName == "idx_sim_iccid_tenant") {
		return sim.ErrICCIDAlreadyRegistered
	}
	return err
}

func (r *simRepository) GetByID(ctx context.Context, tenantID, simID string) (*sim.SIMRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT sim_id, tenant_id, brand_id, iccid, eid, imsi, msisdn,
		       sim_type, status,
		       COALESCE(assigned_customer_id::text,''), COALESCE(assigned_account_id::text,''),
		       COALESCE(assigned_subscriber_id::text,''),
		       COALESCE(provisioning_id::text,''), COALESCE(order_id::text,''),
		       jurisdiction_code, correlation_id, trace_id,
		       created_at, updated_at
		FROM ordering.sim_records
		WHERE sim_id=$1::uuid AND tenant_id=$2::uuid
	`, simID, tenantID))
}

func (r *simRepository) GetByICCID(ctx context.Context, tenantID, iccid string) (*sim.SIMRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT sim_id, tenant_id, brand_id, iccid, eid, imsi, msisdn,
		       sim_type, status,
		       COALESCE(assigned_customer_id::text,''), COALESCE(assigned_account_id::text,''),
		       COALESCE(assigned_subscriber_id::text,''),
		       COALESCE(provisioning_id::text,''), COALESCE(order_id::text,''),
		       jurisdiction_code, correlation_id, trace_id,
		       created_at, updated_at
		FROM ordering.sim_records
		WHERE iccid=$1 AND tenant_id=$2::uuid
	`, iccid, tenantID))
}

func (r *simRepository) GetByMSISDN(ctx context.Context, tenantID, msisdn string) (*sim.SIMRecord, error) {
	db := GetQueryer(ctx, r.pool)
	return r.scan(db.QueryRow(ctx, `
		SELECT sim_id, tenant_id, brand_id, iccid, eid, imsi, msisdn,
		       sim_type, status,
		       COALESCE(assigned_customer_id::text,''), COALESCE(assigned_account_id::text,''),
		       COALESCE(assigned_subscriber_id::text,''),
		       COALESCE(provisioning_id::text,''), COALESCE(order_id::text,''),
		       jurisdiction_code, correlation_id, trace_id,
		       created_at, updated_at
		FROM ordering.sim_records
		WHERE msisdn=$1 AND tenant_id=$2::uuid
	`, msisdn, tenantID))
}

func (r *simRepository) scan(row pgx.Row) (*sim.SIMRecord, error) {
	var s sim.SIMRecord
	err := row.Scan(
		&s.SIMID, &s.TenantID, &s.BrandID, &s.ICCID, &s.EID, &s.IMSI, &s.MSISDN,
		&s.SIMType, &s.Status,
		&s.AssignedCustomerID, &s.AssignedAccountID, &s.AssignedSubscriberID,
		&s.ProvisioningID, &s.OrderID,
		&s.JurisdictionCode, &s.CorrelationID, &s.TraceID,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("sim get: %w", err)
	}
	return &s, nil
}

func (r *simRepository) Update(ctx context.Context, s *sim.SIMRecord) error {
	db := GetQueryer(ctx, r.pool)
	s.UpdatedAt = time.Now().UTC()
	query := `
		UPDATE ordering.sim_records
		SET status=$1, imsi=$2, msisdn=$3,
		    assigned_customer_id=NULLIF($4,'')::uuid,
		    assigned_account_id=NULLIF($5,'')::uuid,
		    assigned_subscriber_id=NULLIF($6,'')::uuid,
		    provisioning_id=NULLIF($7,'')::uuid,
		    order_id=NULLIF($8,'')::uuid,
		    updated_at=$9
		WHERE sim_id=$10::uuid AND tenant_id=$11::uuid
	`
	cmd, err := db.Exec(ctx, query,
		s.Status, s.IMSI, s.MSISDN,
		s.AssignedCustomerID, s.AssignedAccountID, s.AssignedSubscriberID,
		s.ProvisioningID, s.OrderID,
		s.UpdatedAt,
		s.SIMID, s.TenantID,
	)
	if err != nil {
		return fmt.Errorf("sim update: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return errors.New("sim record not found or tenant mismatch")
	}
	return nil
}

func (r *simRepository) ListByCustomer(ctx context.Context, tenantID, customerID string, limit, offset int) ([]*sim.SIMRecord, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT sim_id, tenant_id, brand_id, iccid, eid, imsi, msisdn,
		       sim_type, status,
		       COALESCE(assigned_customer_id::text,''), COALESCE(assigned_account_id::text,''),
		       COALESCE(assigned_subscriber_id::text,''),
		       COALESCE(provisioning_id::text,''), COALESCE(order_id::text,''),
		       jurisdiction_code, correlation_id, trace_id,
		       created_at, updated_at
		FROM ordering.sim_records
		WHERE tenant_id=$1::uuid AND assigned_customer_id=$2::uuid
		ORDER BY created_at DESC LIMIT $3 OFFSET $4
	`
	rows, err := db.Query(ctx, query, tenantID, customerID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("sim list: %w", err)
	}
	defer rows.Close()

	var sims []*sim.SIMRecord
	for rows.Next() {
		var s sim.SIMRecord
		if err := rows.Scan(
			&s.SIMID, &s.TenantID, &s.BrandID, &s.ICCID, &s.EID, &s.IMSI, &s.MSISDN,
			&s.SIMType, &s.Status,
			&s.AssignedCustomerID, &s.AssignedAccountID, &s.AssignedSubscriberID,
			&s.ProvisioningID, &s.OrderID,
			&s.JurisdictionCode, &s.CorrelationID, &s.TraceID,
			&s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("sim list scan: %w", err)
		}
		sims = append(sims, &s)
	}
	return sims, rows.Err()
}

var holderQueries = map[string]string{
	sim.HolderBySIM: `SELECT assigned_customer_id AS id, updated_at AS at FROM ordering.sim_records WHERE tenant_id = $1::uuid AND iccid = $2`,
	// A US number is stored with or without its country code.
	sim.HolderByPhone: `SELECT assigned_customer_id AS id, updated_at AS at FROM ordering.sim_records
		WHERE tenant_id = $1::uuid AND msisdn <> '' AND ltrim(msisdn, '+') IN ($2::text, '1' || $2::text, regexp_replace($2::text, '^1([0-9]{10})$', '\1'))
		  AND status IN ('ACTIVATED', 'SUSPENDED')`,
	sim.HolderByOrder: `SELECT customer_id AS id, created_at AS at FROM ordering.orders WHERE tenant_id = $1::uuid AND order_id::text = lower($2)
		UNION ALL SELECT customer_id, created_at FROM ordering.order_activations WHERE tenant_id = $1::uuid AND external_order_reference = $2`,
}

func (r *simRepository) Holders(ctx context.Context, tenantID, by, value string) ([]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT id::text FROM (`+holderQueries[by]+`) f
		WHERE id IS NOT NULL GROUP BY id ORDER BY max(at) DESC LIMIT 50`, tenantID, value)
	if err != nil {
		return nil, fmt.Errorf("holders: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
