package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/simimport"
)

type simImportRepository struct{ pool *pgxpool.Pool }

// NewSIMImportRepository stores SIM import batches (migration 000009).
func NewSIMImportRepository(pool *pgxpool.Pool) simimport.Repository {
	return &simImportRepository{pool: pool}
}

const batchColumns = `batch_id::text, tenant_id::text, brand_id::text, batch_reference, source_account, source_file_name,
	source_file_sha256, snapshot_at, jurisdiction_code, total_rows, accepted_rows, quarantined_rows, duplicate_rows,
	published_rows, already_held_rows, refused_other_tenant, status, staged_by, COALESCE(decided_by,''), decided_at,
	COALESCE(decision_note,''), version, created_at`

func scanBatch(row pgx.Row) (*simimport.Batch, error) {
	var b simimport.Batch
	err := row.Scan(&b.BatchID, &b.TenantID, &b.BrandID, &b.BatchReference, &b.SourceAccount, &b.SourceFileName,
		&b.SourceFileSHA256, &b.SnapshotAt, &b.JurisdictionCode, &b.TotalRows, &b.AcceptedRows, &b.QuarantinedRows,
		&b.DuplicateRows, &b.PublishedRows, &b.AlreadyHeldRows, &b.RefusedOtherTenant, &b.Status, &b.StagedBy,
		&b.DecidedBy, &b.DecidedAt, &b.DecisionNote, &b.Version, &b.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *simImportRepository) Create(ctx context.Context, b *simimport.Batch, rows []simimport.Row) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO ordering.sim_import_batches
		(tenant_id, brand_id, batch_reference, source_account, source_file_name, source_file_sha256, snapshot_at,
		 jurisdiction_code, total_rows, accepted_rows, quarantined_rows, duplicate_rows, staged_by, created_by, updated_by,
		 source_system)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13, $13, 'SIM_IMPORT')
		RETURNING batch_id::text, status, version, created_at`,
		b.TenantID, b.BrandID, b.BatchReference, b.SourceAccount, b.SourceFileName, b.SourceFileSHA256, b.SnapshotAt,
		b.JurisdictionCode, b.TotalRows, b.AcceptedRows, b.QuarantinedRows, b.DuplicateRows, b.StagedBy,
	).Scan(&b.BatchID, &b.Status, &b.Version, &b.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return simimport.ErrReferenceConflict
	}
	if err != nil {
		return fmt.Errorf("stage SIM import batch: %w", err)
	}
	n := len(rows)
	nums, iccids, eids, types, statuses, outcomes, reasons :=
		make([]int32, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i, row := range rows {
		nums[i], iccids[i], eids[i], types[i] = int32(row.RowNumber), row.ICCID, row.EID, row.SIMType
		statuses[i], outcomes[i], reasons[i] = row.ProviderStatus, row.Outcome, row.Reason
	}
	_, err = db.Exec(ctx, `INSERT INTO ordering.sim_import_rows
		(batch_id, tenant_id, brand_id, row_number, iccid, eid, sim_type, provider_status, outcome, reason,
		 jurisdiction_code, created_by, updated_by, source_system)
		SELECT $1::uuid, $2::uuid, $3::uuid, n, i, e, t, s, o, r, $11, $12, $12, 'SIM_IMPORT'
		  FROM unnest($4::int[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[], $10::text[]) AS x(n, i, e, t, s, o, r)`,
		b.BatchID, b.TenantID, b.BrandID, nums, iccids, eids, types, statuses, outcomes, reasons,
		b.JurisdictionCode, b.StagedBy)
	if err != nil {
		return fmt.Errorf("stage SIM import rows: %w", err)
	}
	return nil
}

func (r *simImportRepository) GetByID(ctx context.Context, tenantID, brandID, batchID string) (*simimport.Batch, error) {
	return r.getOne(ctx, `batch_id = $3::uuid`, tenantID, brandID, batchID)
}

func (r *simImportRepository) GetByReference(ctx context.Context, tenantID, brandID, reference string) (*simimport.Batch, error) {
	return r.getOne(ctx, `batch_reference = $3`, tenantID, brandID, reference)
}

// getOne reads one batch of the tenant's brand. Another brand's batch, even of
// the same tenant, is not found: nothing tells the caller it exists.
func (r *simImportRepository) getOne(ctx context.Context, where, tenantID, brandID, key string) (*simimport.Batch, error) {
	b, err := scanBatch(GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT `+batchColumns+`
		FROM ordering.sim_import_batches
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND `+where+` AND deleted_at IS NULL`, tenantID, brandID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get SIM import batch: %w", err)
	}
	return b, nil
}

func (r *simImportRepository) List(ctx context.Context, tenantID, brandID string, limit int) ([]simimport.Batch, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+batchColumns+`
		FROM ordering.sim_import_batches
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND deleted_at IS NULL
		ORDER BY created_at DESC LIMIT $3`, tenantID, brandID, limit)
	if err != nil {
		return nil, fmt.Errorf("list SIM import batches: %w", err)
	}
	defer rows.Close()
	out := []simimport.Batch{}
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

func (r *simImportRepository) Rows(ctx context.Context, tenantID, brandID, batchID, outcome string, limit, offset int) ([]simimport.Row, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT row_id::text, row_number, iccid, eid, sim_type, provider_status, outcome, reason
		FROM ordering.sim_import_rows
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND batch_id = $3::uuid AND ($4 = '' OR outcome = $4) AND deleted_at IS NULL
		ORDER BY row_number LIMIT $5 OFFSET $6`, tenantID, brandID, batchID, outcome, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list SIM import rows: %w", err)
	}
	return scanRows(rows)
}

func (r *simImportRepository) AcceptedAfter(ctx context.Context, tenantID, brandID, batchID, afterICCID string, limit int) ([]simimport.Row, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT row_id::text, row_number, iccid, eid, sim_type, provider_status, outcome, reason
		FROM ordering.sim_import_rows
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND batch_id = $3::uuid AND outcome = 'ACCEPTED'
		  AND iccid > $4 AND deleted_at IS NULL
		ORDER BY iccid LIMIT $5`, tenantID, brandID, batchID, afterICCID, limit)
	if err != nil {
		return nil, fmt.Errorf("list accepted SIM import rows: %w", err)
	}
	return scanRows(rows)
}

func scanRows(rows pgx.Rows) ([]simimport.Row, error) {
	defer rows.Close()
	out := []simimport.Row{}
	for rows.Next() {
		var x simimport.Row
		if err := rows.Scan(&x.RowID, &x.RowNumber, &x.ICCID, &x.EID, &x.SIMType, &x.ProviderStatus, &x.Outcome, &x.Reason); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (r *simImportRepository) Decide(ctx context.Context, b *simimport.Batch) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE ordering.sim_import_batches
		SET status = $4, decided_by = $5, decided_at = $6, decision_note = $7,
		    published_rows = $8, already_held_rows = $9, refused_other_tenant = $10,
		    updated_by = $5, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND brand_id = $11::uuid AND batch_id = $2::uuid AND version = $3 AND status = 'STAGED' AND deleted_at IS NULL
		RETURNING version`,
		b.TenantID, b.BatchID, b.Version, b.Status, b.DecidedBy, b.DecidedAt, b.DecisionNote,
		b.PublishedRows, b.AlreadyHeldRows, b.RefusedOtherTenant, b.BrandID).Scan(&b.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return simimport.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("decide SIM import batch: %w", err)
	}
	return nil
}
