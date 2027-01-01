package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/lineadoption"
)

type lineAdoptionRepository struct{ pool *pgxpool.Pool }

// NewLineAdoptionRepository keeps lines that were live before ZoikoNex
// (migration 000017).
func NewLineAdoptionRepository(pool *pgxpool.Pool) lineadoption.Repository {
	return &lineAdoptionRepository{pool: pool}
}

const adoptionColumns = `batch_id::text, tenant_id::text, brand_id::text, source_account, report_path, to_char(report_date, 'YYYY-MM-DD'),
	report_sha256, total_lines, adopt_active, adopt_suspended, already_held, deactivated, exceptions, open_exceptions, not_on_report,
	lines_new, lines_gone, lines_changed, status, created_by, created_at, COALESCE(decided_by, ''), decided_at, decision_note,
	COALESCE(undone_by, ''), undone_at, undo_note, evidence_id, version`

func scanAdoption(row pgx.CollectableRow) (lineadoption.Batch, error) {
	var b lineadoption.Batch
	err := row.Scan(&b.ID, &b.TenantID, &b.BrandID, &b.SourceAccount, &b.ReportPath, &b.ReportDate, &b.ReportSHA256, &b.TotalLines,
		&b.AdoptActive, &b.AdoptSuspended, &b.AlreadyHeld, &b.Deactivated, &b.Exceptions, &b.OpenExceptions, &b.NotOnReport,
		&b.LinesNew, &b.LinesGone, &b.LinesChanged, &b.Status, &b.CreatedBy, &b.CreatedAt, &b.DecidedBy, &b.DecidedAt, &b.DecisionNote,
		&b.UndoneBy, &b.UndoneAt, &b.UndoNote, &b.EvidenceID, &b.Version)
	return b, err
}

func (r *lineAdoptionRepository) batches(ctx context.Context, where string, args ...any) ([]lineadoption.Batch, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+adoptionColumns+` FROM ordering.line_adoption_batches
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("read line adoptions: %w", err)
	}
	return pgx.CollectRows(rows, scanAdoption)
}

func first(list []lineadoption.Batch, err error) (*lineadoption.Batch, error) {
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func forUpdate(lock bool) string {
	if lock {
		return ` FOR UPDATE`
	}
	return ``
}

func (r *lineAdoptionRepository) Get(ctx context.Context, tenantID, brandID, id string, lock bool) (*lineadoption.Batch, error) {
	return first(r.batches(ctx, `batch_id = $3::uuid`+forUpdate(lock), tenantID, brandID, id))
}

func (r *lineAdoptionRepository) Latest(ctx context.Context, tenantID, brandID string, lock bool) (*lineadoption.Batch, error) {
	return first(r.batches(ctx, `deleted_at IS NULL ORDER BY created_at DESC, batch_id LIMIT 1`+forUpdate(lock), tenantID, brandID))
}

func (r *lineAdoptionRepository) List(ctx context.Context, tenantID, brandID string, limit int) ([]lineadoption.Batch, error) {
	return r.batches(ctx, `deleted_at IS NULL ORDER BY created_at DESC, batch_id LIMIT $3`, tenantID, brandID, limit)
}

func (r *lineAdoptionRepository) Create(ctx context.Context, b *lineadoption.Batch, rows []lineadoption.Row) error {
	db := GetQueryer(ctx, r.pool)
	err := db.QueryRow(ctx, `INSERT INTO ordering.line_adoption_batches
		(tenant_id, brand_id, source_account, report_path, report_date, report_sha256, total_lines, exceptions, open_exceptions, created_by, updated_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::text::date, $6, $7, $7, $7, $8, $8) RETURNING batch_id::text, status, version, created_at`,
		b.TenantID, b.BrandID, b.SourceAccount, b.ReportPath, b.ReportDate, b.ReportSHA256, len(rows), b.CreatedBy,
	).Scan(&b.ID, &b.Status, &b.Version, &b.CreatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return lineadoption.Conflict("another report is under review")
	}
	if err != nil {
		return fmt.Errorf("stage line adoption: %w", err)
	}
	// Every line starts as not checked; Save writes what is found.
	batch := &pgx.Batch{}
	for i := range rows {
		x := &rows[i]
		batch.Queue(`INSERT INTO ordering.line_adoption_rows (batch_id, tenant_id, brand_id, row_number, msisdn, iccid, report_state,
				billing_code, bundle_id, activation_date, outcome, reason, created_by, updated_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, 'EXCEPTION', 'NOT_CHECKED', $11, $11) RETURNING row_id::text`,
			b.ID, b.TenantID, b.BrandID, x.Number, x.MSISDN, x.ICCID, x.State, x.BillingCode, x.BundleID, x.ActivationDate, b.CreatedBy).
			QueryRow(func(row pgx.Row) error { return row.Scan(&x.ID) })
	}
	return r.send(ctx, batch)
}

type batchSender interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

func (r *lineAdoptionRepository) send(ctx context.Context, batch *pgx.Batch) error {
	if batch.Len() == 0 {
		return nil
	}
	db, ok := GetQueryer(ctx, r.pool).(batchSender)
	if !ok {
		return errors.New("line adoption: the connection takes no batches")
	}
	if err := db.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("write lines: %w", err)
	}
	return nil
}

// numberKey is a phone number without a plus sign or the US country code.
func numberKey(col string) string {
	return `regexp_replace(ltrim(` + col + `, '+'), '^1([0-9]{10})$', '\1')`
}

// A SIM or number is looked for across tenants: one that another company or
// brand holds must stop the line. Only that it is held is told.
func (r *lineAdoptionRepository) Rows(ctx context.Context, b *lineadoption.Batch) ([]lineadoption.Row, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		WITH live AS MATERIALIZED (
			SELECT sim_id, tenant_id, brand_id, `+numberKey("msisdn")+` AS number FROM ordering.sim_records
			 WHERE status IN ('ACTIVATED','SUSPENDED') AND deleted_at IS NULL AND msisdn <> ''
		)
		SELECT r.row_id::text, r.row_number, r.msisdn, r.iccid, r.report_state, r.billing_code, r.bundle_id, r.activation_date,
		       r.carrier_state, r.carrier_msisdn_last4, r.plan_reference, r.checked_at, COALESCE(r.customer_id::text, ''),
		       COALESCE(r.account_id::text, ''), COALESCE(r.product_id::text, ''), r.sim_type, r.jurisdiction_code, r.data_residency_region,
		       r.answer, r.answered_reason, r.answered_by, r.answered_at, r.outcome, r.reason,
		       CASE WHEN s.tenant_id <> r.tenant_id OR other.tenant THEN '`+lineadoption.OtherTenant+`'
		            WHEN s.brand_id <> r.brand_id OR other.brand THEN '`+lineadoption.OtherBrand+`'
		            WHEN s.status IN ('ACTIVATED','SUSPENDED') AND s.deleted_at IS NULL AND `+numberKey("s.msisdn")+` = `+numberKey("r.msisdn")+`
		                 THEN CASE s.status WHEN 'ACTIVATED' THEN '`+lineadoption.HeldActive+`' ELSE '`+lineadoption.HeldSuspended+`' END
		            WHEN s.sim_id IS NOT NULL AND NOT (s.assigned_customer_id IS NULL AND (s.deleted_at IS NOT NULL OR s.status = 'INVENTORY'))
		                 THEN '`+lineadoption.SIMInUse+`'
		            WHEN other.any THEN '`+lineadoption.NumberInUse+`'
		            ELSE '' END,
		       COALESCE((SELECT l.sim_id::text FROM ordering.adopted_lines l WHERE l.batch_id = r.batch_id AND l.sim_id = s.sim_id AND l.status = 'ACTIVE'), '')
		  FROM ordering.line_adoption_rows r
		  LEFT JOIN ordering.sim_records s ON `+iccidKeySQL("s.iccid")+` = r.iccid AND r.iccid <> ''
		  LEFT JOIN LATERAL (
			SELECT bool_or(TRUE) AS any, bool_or(live.tenant_id <> r.tenant_id) AS tenant, bool_or(live.brand_id <> r.brand_id) AS brand
			  FROM live WHERE live.number = `+numberKey("r.msisdn")+` AND live.sim_id IS DISTINCT FROM s.sim_id AND r.report_state <> 'DEACTIVATED'
		  ) other ON TRUE
		 WHERE r.tenant_id = $1::uuid AND r.brand_id = $2::uuid AND r.batch_id = $3::uuid ORDER BY r.row_number`, b.TenantID, b.BrandID, b.ID)
	if err != nil {
		return nil, fmt.Errorf("read lines: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (lineadoption.Row, error) {
		var x lineadoption.Row
		err := row.Scan(&x.ID, &x.Number, &x.MSISDN, &x.ICCID, &x.State, &x.BillingCode, &x.BundleID, &x.ActivationDate,
			&x.CarrierState, &x.CarrierLast4, &x.PlanReference, &x.CheckedAt, &x.CustomerID, &x.AccountID, &x.ProductID, &x.SIMType,
			&x.Jurisdiction, &x.Region, &x.Answer, &x.AnsweredReason, &x.AnsweredBy, &x.AnsweredAt, &x.Outcome, &x.Reason,
			&x.Held, &x.SIMID)
		return x, err
	})
}

func (r *lineAdoptionRepository) Save(ctx context.Context, b *lineadoption.Batch, rows []lineadoption.Row, actor string) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `UPDATE ordering.line_adoption_batches SET
			adopt_active = $5, adopt_suspended = $6, already_held = $7, deactivated = $8, exceptions = $9, open_exceptions = $10, not_on_report = $11,
			lines_new = $12, lines_gone = $13, lines_changed = $14, status = $15, decided_by = NULLIF($16, ''), decided_at = $17, decision_note = $18,
			undone_by = NULLIF($19, ''), undone_at = $20, undo_note = $21, evidence_id = $22, updated_by = $23, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND batch_id = $3::uuid AND version = $4 RETURNING version`,
		b.TenantID, b.BrandID, b.ID, b.Version, b.AdoptActive, b.AdoptSuspended, b.AlreadyHeld, b.Deactivated, b.Exceptions, b.OpenExceptions,
		b.NotOnReport, b.LinesNew, b.LinesGone, b.LinesChanged, b.Status, b.DecidedBy, b.DecidedAt, b.DecisionNote, b.UndoneBy, b.UndoneAt,
		b.UndoNote, b.EvidenceID, actor).Scan(&b.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return lineadoption.ErrStale
	}
	if err != nil {
		return fmt.Errorf("save line adoption: %w", err)
	}
	batch := &pgx.Batch{}
	for _, x := range rows {
		batch.Queue(`UPDATE ordering.line_adoption_rows SET carrier_state = $3, carrier_msisdn_last4 = $4, plan_reference = $5, checked_at = $6,
				customer_id = NULLIF($7, '')::uuid, account_id = NULLIF($8, '')::uuid, product_id = NULLIF($9, '')::uuid, sim_type = $10,
				jurisdiction_code = $11, data_residency_region = COALESCE(NULLIF($12, ''), data_residency_region),
				answer = $13, answered_reason = $14, answered_by = $15, answered_at = $16, outcome = $17, reason = $18,
				updated_by = $19, updated_at = NOW(), version = version + 1
			WHERE tenant_id = $1::uuid AND row_id = $2::uuid`,
			b.TenantID, x.ID, x.CarrierState, x.CarrierLast4, x.PlanReference, x.CheckedAt, x.CustomerID, x.AccountID, x.ProductID, x.SIMType,
			x.Jurisdiction, x.Region, x.Answer, x.AnsweredReason, x.AnsweredBy, x.AnsweredAt, x.Outcome, x.Reason, actor)
	}
	return r.send(ctx, batch)
}

func (r *lineAdoptionRepository) SIMTypes(ctx context.Context, tenantID, brandID string, iccids []string) (map[string]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT iccid, min(sim_type) FROM ordering.sim_import_rows
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND iccid = ANY($3) AND sim_type IN ('PHYSICAL','ESIM') AND deleted_at IS NULL
		 GROUP BY iccid HAVING min(sim_type) = max(sim_type)`, tenantID, brandID, iccids)
	if err != nil {
		return nil, fmt.Errorf("read SIM types: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var iccid, kind string
		if err := rows.Scan(&iccid, &kind); err != nil {
			return nil, err
		}
		out[iccid] = kind
	}
	return out, rows.Err()
}

func (r *lineAdoptionRepository) NotOnReport(ctx context.Context, b *lineadoption.Batch) (n int, err error) {
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT count(*) FROM ordering.sim_records s
		WHERE s.tenant_id = $1::uuid AND s.brand_id = $2::uuid AND s.status IN ('ACTIVATED','SUSPENDED') AND s.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM ordering.line_adoption_rows r WHERE r.batch_id = $3::uuid AND r.iccid = `+iccidKeySQL("s.iccid")+`)`,
		b.TenantID, b.BrandID, b.ID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count lines missing from the report: %w", err)
	}
	return n, nil
}

func (r *lineAdoptionRepository) Adopt(ctx context.Context, b *lineadoption.Batch, x *lineadoption.Row, actor string) error {
	db := GetQueryer(ctx, r.pool)
	args := []any{b.TenantID, b.BrandID, x.ICCID, x.MSISDN, x.SIMType, x.SIMStatus(), x.CustomerID, x.AccountID, x.Jurisdiction, x.Region, x.CheckedAt, b.EvidenceID, actor}
	// A SIM taken from stock, or taken back out by an undo, is used again: one
	// ICCID has one record.
	err := db.QueryRow(ctx, `UPDATE ordering.sim_records SET msisdn = $4, sim_type = $5, status = $6, assigned_customer_id = $7::uuid,
			assigned_account_id = $8::uuid, jurisdiction_code = $9, data_residency_region = $10, provider_verification = 'VERIFIED',
			provider_verified_at = $11, provider_verified_by = $13, evidence_id = $12, deleted_at = NULL, updated_by = $13, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND `+iccidKeySQL("iccid")+` = $3 AND assigned_customer_id IS NULL
		  AND (deleted_at IS NOT NULL OR status = 'INVENTORY') RETURNING sim_id::text`, args...).Scan(&x.SIMID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = db.QueryRow(ctx, `INSERT INTO ordering.sim_records (tenant_id, brand_id, iccid, msisdn, sim_type, status, assigned_customer_id,
				assigned_account_id, jurisdiction_code, data_residency_region, provider_verification, provider_verified_at, provider_verified_by,
				evidence_id, source_system, created_by, updated_by)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::uuid, $8::uuid, $9, $10, 'VERIFIED', $11, $13, $12, '`+lineadoption.SourceSystem+`', $13, $13)
			RETURNING sim_id::text`, args...).Scan(&x.SIMID)
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return lineadoption.Conflict("the SIM on row %d was taken meanwhile; read the batch again", x.Number)
	}
	if err != nil {
		return fmt.Errorf("record the line's SIM: %w", err)
	}
	var since *time.Time
	if day, err := time.Parse(time.DateOnly, x.ActivationDate); err == nil {
		since = &day
	}
	_, err = db.Exec(ctx, `INSERT INTO ordering.adopted_lines (batch_id, tenant_id, brand_id, sim_id, customer_id, account_id, product_id, plan_reference,
			billing_code, activated_on, adopted_state, report_date, report_sha256, jurisdiction_code, data_residency_region, evidence_id, created_by, updated_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, $7::uuid, $8, $9, $10, $11, $12::text::date, $13, $14, $15, $16, $17, $17)`,
		b.ID, b.TenantID, b.BrandID, x.SIMID, x.CustomerID, x.AccountID, x.ProductID, x.PlanReference, x.BillingCode, since, x.SIMStatus(),
		b.ReportDate, b.ReportSHA256, x.Jurisdiction, x.Region, b.EvidenceID, actor)
	if err != nil {
		return fmt.Errorf("record the adopted line: %w", err)
	}
	return nil
}

func (r *lineAdoptionRepository) ChangedSince(ctx context.Context, b *lineadoption.Batch) (n int, err error) {
	err = GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT count(*) FROM ordering.adopted_lines l
		JOIN ordering.sim_records s ON s.tenant_id = l.tenant_id AND s.sim_id = l.sim_id
		WHERE l.tenant_id = $1::uuid AND l.batch_id = $2::uuid AND l.status = 'ACTIVE'
		  AND (s.status <> l.adopted_state OR EXISTS (SELECT 1 FROM ordering.line_actions a
		        WHERE a.tenant_id = l.tenant_id AND (a.sim_id = l.sim_id OR a.new_sim_id = l.sim_id) AND a.status <> 'REFUSED'))`,
		b.TenantID, b.ID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("read changes to adopted lines: %w", err)
	}
	return n, nil
}

// Undo leaves the SIM records marked as deleted, so the SIMs, which are still
// live at the carrier, can never be imported into stock.
func (r *lineAdoptionRepository) Undo(ctx context.Context, b *lineadoption.Batch, actor string) error {
	_, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		WITH undone AS (
			UPDATE ordering.adopted_lines SET status = 'UNDONE', updated_by = $3, updated_at = NOW(), version = version + 1
			 WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND status = 'ACTIVE' RETURNING sim_id
		), unmarked AS (
			UPDATE ordering.line_allocations l SET deleted_at = NOW(), deleted_by = $3, updated_by = $3, updated_at = NOW(), version = l.version + 1
			  FROM undone WHERE l.tenant_id = $1::uuid AND l.sim_id = undone.sim_id AND l.deleted_at IS NULL
		)
		UPDATE ordering.sim_records s SET status = 'INVENTORY', provider_verification = 'UNVERIFIED', provider_verified_at = NULL, msisdn = '',
		       assigned_customer_id = NULL, assigned_account_id = NULL, deleted_at = NOW(), updated_by = $3, updated_at = NOW(), version = s.version + 1
		  FROM undone WHERE s.tenant_id = $1::uuid AND s.sim_id = undone.sim_id`, b.TenantID, b.ID, actor)
	if err != nil {
		return fmt.Errorf("undo line adoption: %w", err)
	}
	return nil
}

func (r *lineAdoptionRepository) Products(ctx context.Context, tenantID, brandID string) (map[string][]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT plan_reference, product_id::text FROM ordering.product_fulfilment_routes
		WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND status = 'ACTIVE' AND deleted_at IS NULL AND plan_reference <> ''
		ORDER BY plan_reference, product_id`, tenantID, brandID)
	if err != nil {
		return nil, fmt.Errorf("read the brand's plans: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var plan, product string
		if err := rows.Scan(&plan, &product); err != nil {
			return nil, err
		}
		out[plan] = append(out[plan], product)
	}
	return out, rows.Err()
}
