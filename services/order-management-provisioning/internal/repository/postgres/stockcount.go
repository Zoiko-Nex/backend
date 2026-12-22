package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/stockcount"
)

type stockCountRepository struct{ pool *pgxpool.Pool }

// NewStockCountRepository stores physical SIM stock counts (migration 000013).
// It writes only the three stock-count tables; sim_records and custody are
// read, never changed or locked.
func NewStockCountRepository(pool *pgxpool.Pool) stockcount.Repository {
	return &stockCountRepository{pool: pool}
}

// reconcileSQL compares one count with the brand's SIMs and stores the count,
// its lines and its findings, in one statement: the totals are computed
// before the (immutable) header row is written, so nothing is ever updated.
//
// brand_sims is the brand's SIMs only (another tenant's or brand's SIM never
// matches, so its ICCID reads as not registered), keyed by the ICCID identity
// of migration 000011 and with the custody location in the same stable form
// as location codes. Plain reads: no FOR UPDATE, so reservations never wait.
//
// $1 tenant  $2 brand  $3 location_code  $4..$7 lines  $8 count_reference
// $9 payload_sha256  $10 counted_by  $11 counted_at  $12 declared_total
// $13 reconciled_at  $14 created_by
var reconcileSQL = `
WITH lines AS (
	SELECT n AS line_number, sub AS submitted_iccid, k AS iccid, o AS outcome
	  FROM unnest($4::int[], $5::text[], $6::text[], $7::text[]) AS x(n, sub, k, o)
),
counted AS (
	SELECT iccid, array_agg(line_number ORDER BY line_number) AS line_numbers
	  FROM lines WHERE outcome <> 'INVALID' GROUP BY iccid
),
brand_sims AS MATERIALIZED (
	SELECT sim_id, ` + iccidKeySQL("iccid") + ` AS k, status, provider_verification, custody_state,
	       custody_location, upper(btrim(custody_location)) AS loc, sim_type, order_id,
	       (status IN ('ASSIGNED','ACTIVATED') OR order_id IS NOT NULL OR provisioning_id IS NOT NULL
	        OR assigned_customer_id IS NOT NULL OR assigned_account_id IS NOT NULL
	        OR assigned_subscriber_id IS NOT NULL) AS assigned
	  FROM ordering.sim_records
	 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND deleted_at IS NULL
),
findings AS (
	SELECT 'INVALID_ICCID'::text AS category, 'LOCATION'::text AS scope, l.submitted_iccid::text AS iccid,
	       ARRAY[l.line_number] AS line_numbers, NULL::uuid AS sim_id, NULL::text AS status,
	       NULL::text AS verification, NULL::text AS custody_state, NULL::text AS custody_location,
	       NULL::text AS sim_type, NULL::boolean AS assigned, NULL::uuid AS order_id
	  FROM lines l WHERE l.outcome = 'INVALID'
	UNION ALL
	SELECT 'DUPLICATE_IN_COUNT', 'LOCATION', c.iccid, c.line_numbers, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL
	  FROM counted c WHERE cardinality(c.line_numbers) > 1
	UNION ALL
	SELECT 'COUNTED_NOT_REGISTERED', 'LOCATION', c.iccid, c.line_numbers, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL
	  FROM counted c LEFT JOIN brand_sims b ON b.k = c.iccid
	 WHERE b.sim_id IS NULL
	UNION ALL
	SELECT 'COUNTED_CUSTODY_MISMATCH', 'LOCATION', c.iccid, c.line_numbers, b.sim_id, b.status,
	       b.provider_verification, b.custody_state, b.custody_location, b.sim_type, b.assigned, b.order_id
	  FROM counted c JOIN brand_sims b ON b.k = c.iccid
	 WHERE NOT (b.sim_type = 'PHYSICAL' AND b.custody_state = 'IN_STOCK' AND b.loc = $3)
	UNION ALL
	SELECT 'REGISTERED_NOT_COUNTED', 'LOCATION', b.k, '{}'::int[], b.sim_id, b.status,
	       b.provider_verification, b.custody_state, b.custody_location, b.sim_type, b.assigned, b.order_id
	  FROM brand_sims b LEFT JOIN counted c ON c.iccid = b.k
	 WHERE b.sim_type = 'PHYSICAL' AND b.custody_state = 'IN_STOCK' AND b.loc = $3 AND c.iccid IS NULL
	UNION ALL
	SELECT 'IN_STOCK_NOT_VERIFIED', 'LOCATION', b.k, COALESCE(c.line_numbers, '{}'::int[]), b.sim_id, b.status,
	       b.provider_verification, b.custody_state, b.custody_location, b.sim_type, b.assigned, b.order_id
	  FROM brand_sims b LEFT JOIN counted c ON c.iccid = b.k
	 WHERE b.custody_state = 'IN_STOCK' AND b.loc = $3 AND b.provider_verification <> 'VERIFIED'
	UNION ALL
	SELECT 'LOST_OR_RETIRED_ASSIGNED', 'BRAND', b.k, COALESCE(c.line_numbers, '{}'::int[]), b.sim_id, b.status,
	       b.provider_verification, b.custody_state, b.custody_location, b.sim_type, b.assigned, b.order_id
	  FROM brand_sims b LEFT JOIN counted c ON c.iccid = b.k
	 WHERE b.custody_state IN ('LOST','RETIRED') AND b.assigned
),
line_totals AS (
	SELECT count(*)::int AS line_count,
	       count(*) FILTER (WHERE outcome = 'VALID')::int AS valid_lines,
	       count(*) FILTER (WHERE outcome = 'INVALID')::int AS invalid_lines,
	       count(*) FILTER (WHERE outcome = 'DUPLICATE')::int AS duplicate_lines
	  FROM lines
),
finding_totals AS (
	SELECT count(*) FILTER (WHERE category = 'INVALID_ICCID')::int AS f_invalid,
	       count(*) FILTER (WHERE category = 'DUPLICATE_IN_COUNT')::int AS f_duplicate,
	       count(*) FILTER (WHERE category = 'COUNTED_NOT_REGISTERED')::int AS f_not_registered,
	       count(*) FILTER (WHERE category = 'COUNTED_CUSTODY_MISMATCH')::int AS f_mismatch,
	       count(*) FILTER (WHERE category = 'REGISTERED_NOT_COUNTED')::int AS f_not_counted,
	       count(*) FILTER (WHERE category = 'IN_STOCK_NOT_VERIFIED')::int AS f_not_verified,
	       count(*) FILTER (WHERE category = 'LOST_OR_RETIRED_ASSIGNED')::int AS f_lost_assigned
	  FROM findings
),
hdr AS (
	INSERT INTO ordering.sim_stock_counts
		(tenant_id, brand_id, location_code, count_reference, payload_sha256, counted_by, counted_at,
		 declared_total, line_count, valid_lines, invalid_lines, duplicate_lines, distinct_iccids,
		 invalid_iccid_findings, duplicate_in_count_findings, counted_not_registered_findings,
		 counted_custody_mismatch_findings, registered_not_counted_findings, in_stock_not_verified_findings,
		 lost_or_retired_assigned_findings, reconciled_at, created_by, updated_by, source_system)
	SELECT $1::uuid, $2::uuid, $3, $8, $9, $10, $11, $12, lt.line_count, lt.valid_lines, lt.invalid_lines,
	       lt.duplicate_lines, lt.valid_lines, ft.f_invalid, ft.f_duplicate, ft.f_not_registered, ft.f_mismatch,
	       ft.f_not_counted, ft.f_not_verified, ft.f_lost_assigned, $13, $14, $14, 'SIM_STOCK_COUNT'
	  FROM line_totals lt, finding_totals ft
	RETURNING *
),
ins_lines AS (
	INSERT INTO ordering.sim_stock_count_lines
		(count_id, tenant_id, brand_id, line_number, submitted_iccid, iccid, outcome, created_by, updated_by, source_system)
	SELECT h.count_id, $1::uuid, $2::uuid, l.line_number, l.submitted_iccid, l.iccid, l.outcome, $14, $14, 'SIM_STOCK_COUNT'
	  FROM lines l, hdr h
),
ins_findings AS (
	INSERT INTO ordering.sim_stock_count_findings
		(count_id, tenant_id, brand_id, category, scope, iccid, line_numbers, sim_id, observed_status,
		 observed_verification, observed_custody_state, observed_custody_location, observed_sim_type,
		 observed_assigned, observed_order_id, created_by, updated_by, source_system)
	SELECT h.count_id, $1::uuid, $2::uuid, f.category, f.scope, f.iccid, f.line_numbers, f.sim_id, f.status,
	       f.verification, f.custody_state, f.custody_location, f.sim_type, f.assigned, f.order_id, $14, $14, 'SIM_STOCK_COUNT'
	  FROM findings f, hdr h
)
SELECT ` + stockCountColumns + ` FROM hdr`

const stockCountColumns = `count_id::text, tenant_id::text, brand_id::text, count_reference, location_code, counted_by,
	counted_at, declared_total, payload_sha256, line_count, valid_lines, invalid_lines, duplicate_lines, distinct_iccids,
	invalid_iccid_findings, duplicate_in_count_findings, counted_not_registered_findings,
	counted_custody_mismatch_findings, registered_not_counted_findings, in_stock_not_verified_findings,
	lost_or_retired_assigned_findings, status, reconciled_at, created_by, created_at`

func scanStockCount(row pgx.Row) (*stockcount.Count, error) {
	var c stockcount.Count
	var f [7]int
	err := row.Scan(&c.CountID, &c.TenantID, &c.BrandID, &c.CountReference, &c.LocationCode, &c.CountedBy,
		&c.CountedAt, &c.DeclaredTotal, &c.PayloadSHA256, &c.Totals.LineCount, &c.Totals.ValidLines,
		&c.Totals.InvalidLines, &c.Totals.DuplicateLines, &c.Totals.DistinctICCIDs,
		&f[0], &f[1], &f[2], &f[3], &f[4], &f[5], &f[6], &c.Status, &c.ReconciledAt, &c.CreatedBy, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	c.CountedAt, c.ReconciledAt, c.CreatedAt = c.CountedAt.UTC(), c.ReconciledAt.UTC(), c.CreatedAt.UTC()
	c.Findings = make(map[string]int, len(stockcount.Categories))
	for i, k := range stockcount.Categories {
		c.Findings[k] = f[i]
	}
	return &c, nil
}

func (r *stockCountRepository) Reconcile(ctx context.Context, c *stockcount.Count, lines []stockcount.Line) error {
	db := GetQueryer(ctx, r.pool)
	// The comparison must see one snapshot of the brand's SIMs.
	var iso string
	if err := db.QueryRow(ctx, `SELECT current_setting('transaction_isolation')`).Scan(&iso); err != nil {
		return fmt.Errorf("stock count isolation: %w", err)
	}
	if _, inTx := txFromContext(ctx); !inTx || iso != "repeatable read" {
		return stockcount.ErrNotRepeatableRead
	}
	n := len(lines)
	nums, subs, keys, outcomes := make([]int32, n), make([]string, n), make([]string, n), make([]string, n)
	for i, l := range lines {
		nums[i], subs[i], keys[i], outcomes[i] = int32(l.LineNumber), l.SubmittedICCID, l.ICCID, l.Outcome
	}
	got, err := scanStockCount(db.QueryRow(ctx, reconcileSQL,
		c.TenantID, c.BrandID, c.LocationCode, nums, subs, keys, outcomes,
		c.CountReference, c.PayloadSHA256, c.CountedBy, c.CountedAt, c.DeclaredTotal, c.ReconciledAt, c.CreatedBy))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_sim_stock_count_reference" {
		return stockcount.ErrReferenceConflict
	}
	if err != nil {
		return fmt.Errorf("reconcile stock count: %w", err)
	}
	*c = *got
	return nil
}

func (r *stockCountRepository) GetByID(ctx context.Context, tenantID, brandID, countID string) (*stockcount.Count, error) {
	return r.getOne(ctx, `count_id = $3::uuid`, tenantID, brandID, countID)
}

func (r *stockCountRepository) GetByReference(ctx context.Context, tenantID, brandID, reference string) (*stockcount.Count, error) {
	return r.getOne(ctx, `count_reference = $3`, tenantID, brandID, reference)
}

// getOne reads one count of the tenant's brand. Another tenant's or brand's
// count is not found: nothing tells the caller it exists.
func (r *stockCountRepository) getOne(ctx context.Context, where, tenantID, brandID, key string) (*stockcount.Count, error) {
	c, err := scanStockCount(GetQueryer(ctx, r.pool).QueryRow(ctx, `SELECT `+stockCountColumns+`
		  FROM ordering.sim_stock_counts
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND `+where+` AND deleted_at IS NULL`, tenantID, brandID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get stock count: %w", err)
	}
	return c, nil
}

func (r *stockCountRepository) List(ctx context.Context, tenantID, brandID, locationCode string, limit, offset int) ([]stockcount.Count, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT `+stockCountColumns+`
		  FROM ordering.sim_stock_counts
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND ($3 = '' OR location_code = $3) AND deleted_at IS NULL
		 ORDER BY created_at DESC, count_id LIMIT $4 OFFSET $5`, tenantID, brandID, locationCode, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list stock counts: %w", err)
	}
	defer rows.Close()
	out := []stockcount.Count{}
	for rows.Next() {
		c, err := scanStockCount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (r *stockCountRepository) Lines(ctx context.Context, tenantID, brandID, countID, outcome string, limit, offset int) ([]stockcount.Line, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT line_number, submitted_iccid, iccid, outcome
		  FROM ordering.sim_stock_count_lines
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND count_id = $3::uuid AND ($4 = '' OR outcome = $4)
		   AND deleted_at IS NULL
		 ORDER BY line_number LIMIT $5 OFFSET $6`, tenantID, brandID, countID, outcome, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list stock count lines: %w", err)
	}
	defer rows.Close()
	out := []stockcount.Line{}
	for rows.Next() {
		var l stockcount.Line
		if err := rows.Scan(&l.LineNumber, &l.SubmittedICCID, &l.ICCID, &l.Outcome); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *stockCountRepository) Findings(ctx context.Context, tenantID, brandID, countID, category, scope string, limit, offset int) ([]stockcount.Finding, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `SELECT finding_id::text, category, scope, iccid, line_numbers,
		       sim_id::text, observed_status, observed_verification, observed_custody_state, observed_custody_location,
		       observed_sim_type, observed_assigned, observed_order_id::text
		  FROM ordering.sim_stock_count_findings
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND count_id = $3::uuid
		   AND ($4 = '' OR category = $4) AND ($5 = '' OR scope = $5) AND deleted_at IS NULL
		 ORDER BY category, iccid, finding_id LIMIT $6 OFFSET $7`, tenantID, brandID, countID, category, scope, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list stock count findings: %w", err)
	}
	defer rows.Close()
	out := []stockcount.Finding{}
	for rows.Next() {
		var f stockcount.Finding
		var status, verification, state, location, simType *string
		var assigned *bool
		var orderID *string
		if err := rows.Scan(&f.FindingID, &f.Category, &f.Scope, &f.ICCID, &f.LineNumbers, &f.SIMID,
			&status, &verification, &state, &location, &simType, &assigned, &orderID); err != nil {
			return nil, err
		}
		if f.SIMID != nil {
			f.Observed = &stockcount.Observed{Status: deref(status), ProviderVerification: deref(verification),
				CustodyState: deref(state), CustodyLocation: deref(location), SIMType: deref(simType),
				Assigned: assigned != nil && *assigned, OrderID: orderID}
		}
		if f.LineNumbers == nil {
			f.LineNumbers = []int32{}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
