package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/custody"
)

type custodyRepository struct{ pool *pgxpool.Pool }

// NewCustodyRepository reads and changes SIM custody (migration 000010).
func NewCustodyRepository(pool *pgxpool.Pool) custody.Repository {
	return &custodyRepository{pool: pool}
}

func (r *custodyRepository) GetForUpdate(ctx context.Context, tenantID, brandID, iccid string) (*custody.SIM, error) {
	var s custody.SIM
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT sim_id::text, brand_id::text, iccid, sim_type, status,
		       custody_state, custody_location
		  FROM ordering.sim_records
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND deleted_at IS NULL
		   AND `+iccidKeySQL("iccid")+` = `+iccidKeySQL("$3::text")+`
		 FOR UPDATE`, tenantID, brandID, iccid).Scan(&s.SIMID, &s.BrandID, &s.ICCID, &s.SIMType, &s.Status, &s.Custody, &s.Location)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read SIM custody: %w", err)
	}
	return &s, nil
}

func (r *custodyRepository) Apply(ctx context.Context, tenantID string, sim *custody.SIM, e *custody.Event) error {
	db := GetQueryer(ctx, r.pool)
	if _, err := db.Exec(ctx, `UPDATE ordering.sim_records
		   SET custody_state = $3, custody_location = $4, custody_changed_at = NOW(), custody_changed_by = $5,
		       updated_at = NOW(), updated_by = $5, version = version + 1
		 WHERE tenant_id = $1::uuid AND sim_id = $2::uuid`,
		tenantID, sim.SIMID, e.ToState, e.Location, e.CreatedBy); err != nil {
		return fmt.Errorf("set SIM custody: %w", err)
	}
	err := db.QueryRow(ctx, `INSERT INTO ordering.sim_custody_events
		(tenant_id, brand_id, sim_id, iccid, from_state, to_state, location, reason, upload_reference, created_by, updated_by, source_system)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $10, 'SIM_CUSTODY')
		RETURNING event_id::text, created_at`,
		tenantID, sim.BrandID, sim.SIMID, sim.ICCID, e.FromState, e.ToState, e.Location, e.Reason, e.UploadReference, e.CreatedBy,
	).Scan(&e.EventID, &e.CreatedAt)
	if err != nil {
		return fmt.Errorf("record SIM custody event: %w", err)
	}
	return nil
}

// History finds the brand's SIM by its ICCID identity (one SIM at most:
// uq_sim_records_iccid_global), then reads its events through
// idx_sim_custody_events_sim. Another brand's or tenant's SIM is never matched,
// so its history reads as empty, the same as an unknown ICCID.
func (r *custodyRepository) History(ctx context.Context, tenantID, brandID, iccid string) ([]custody.Event, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT e.event_id::text, e.iccid, e.from_state, e.to_state, e.location, e.reason,
		       e.upload_reference, e.created_at, e.created_by
		  FROM ordering.sim_custody_events e
		 WHERE e.tenant_id = $1::uuid AND e.brand_id = $2::uuid AND e.deleted_at IS NULL
		   AND e.sim_id IN (SELECT s.sim_id FROM ordering.sim_records s
		                     WHERE s.tenant_id = $1::uuid AND s.brand_id = $2::uuid
		                       AND `+iccidKeySQL("s.iccid")+` = `+iccidKeySQL("$3::text")+`)
		 ORDER BY e.created_at, e.event_id`, tenantID, brandID, iccid)
	if err != nil {
		return nil, fmt.Errorf("SIM custody history: %w", err)
	}
	defer rows.Close()
	out := []custody.Event{}
	for rows.Next() {
		var e custody.Event
		if err := rows.Scan(&e.EventID, &e.ICCID, &e.FromState, &e.ToState, &e.Location, &e.Reason,
			&e.UploadReference, &e.CreatedAt, &e.CreatedBy); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
