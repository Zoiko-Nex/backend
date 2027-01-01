package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/order-management-provisioning/internal/domain/activation"
)

type activationRepository struct {
	pool *pgxpool.Pool
}

// NewActivationRepository persists retail order activations and the SIM
// inventory operations they need (migration 000008).
func NewActivationRepository(pool *pgxpool.Pool) activation.Repository {
	return &activationRepository{pool: pool}
}

const activationColumns = `
	a.activation_id::text, a.tenant_id::text, a.brand_id::text, a.external_order_reference, a.request_fingerprint,
	a.order_id::text, a.provisioning_id::text, COALESCE(a.sim_id::text, ''), COALESCE(s.iccid, ''),
	a.customer_id::text, a.account_id::text, a.product_id::text, a.sim_type,
	a.plan_reference, a.billing_reference, a.postal_code, a.emergency_address,
	a.carrier_verification, a.expected_provider_plan, a.expected_provider_billing_code,
	a.catalogue_mapping_fingerprint, a.catalogue_mapping_verified_at, a.carrier_codes_verified_at,
	a.payment_provider, a.payment_authorization_ref, a.payment_amount_minor, a.payment_currency,
	a.status, a.provider_status, a.provider_transaction_id, a.provider_result_code, a.confirmed_by,
	a.msisdn, a.failure_code, a.failure_reason, a.checks, a.next_check_at, a.deadline_at,
	a.submitted_at, a.confirmed_at,
	a.country_code, a.jurisdiction_code, a.data_residency_region, a.version, a.correlation_id, a.trace_id,
	COALESCE(a.created_by, ''), COALESCE(a.updated_by, ''), a.created_at, a.updated_at`

const activationFrom = `
	FROM ordering.order_activations a
	LEFT JOIN ordering.sim_records s ON s.tenant_id = a.tenant_id AND s.sim_id = a.sim_id`

func scanActivation(row pgx.Row) (*activation.Activation, error) {
	var a activation.Activation
	var address []byte
	err := row.Scan(
		&a.ActivationID, &a.TenantID, &a.BrandID, &a.ExternalOrderReference, &a.RequestFingerprint,
		&a.OrderID, &a.ProvisioningID, &a.SIMID, &a.ICCID,
		&a.CustomerID, &a.AccountID, &a.ProductID, &a.SIMType,
		&a.PlanReference, &a.BillingReference, &a.PostalCode, &address,
		&a.CarrierVerification, &a.ExpectedProviderPlan, &a.ExpectedProviderBillingCode,
		&a.CatalogueMappingFingerprint, &a.CatalogueMappingVerifiedAt, &a.CarrierCodesVerifiedAt,
		&a.PaymentProvider, &a.PaymentAuthorizationRef, &a.PaymentAmountMinor, &a.PaymentCurrency,
		&a.Status, &a.ProviderStatus, &a.ProviderTransactionID, &a.ProviderResultCode, &a.ConfirmedBy,
		&a.MSISDN, &a.FailureCode, &a.FailureReason, &a.Checks, &a.NextCheckAt, &a.DeadlineAt,
		&a.SubmittedAt, &a.ConfirmedAt,
		&a.CountryCode, &a.JurisdictionCode, &a.DataResidencyRegion, &a.Version, &a.CorrelationID, &a.TraceID,
		&a.CreatedBy, &a.UpdatedBy, &a.CreatedAt, &a.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read order activation: %w", err)
	}
	if len(address) > 0 && string(address) != "null" {
		var ea activation.EmergencyAddress
		if err := json.Unmarshal(address, &ea); err != nil {
			return nil, fmt.Errorf("read emergency address: %w", err)
		}
		a.EmergencyAddress = &ea
	}
	return &a, nil
}

func (r *activationRepository) Create(ctx context.Context, a *activation.Activation) error {
	var address any
	if a.EmergencyAddress != nil {
		b, err := json.Marshal(a.EmergencyAddress)
		if err != nil {
			return err
		}
		address = string(b)
	}
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		INSERT INTO ordering.order_activations (
			activation_id, tenant_id, brand_id, external_order_reference, request_fingerprint,
			order_id, provisioning_id, sim_id, customer_id, account_id, product_id, sim_type,
			plan_reference, billing_reference, postal_code, emergency_address,
			payment_provider, payment_authorization_ref, payment_amount_minor, payment_currency,
			status, next_check_at, deadline_at,
			country_code, jurisdiction_code, data_residency_region,
			correlation_id, trace_id, created_by, updated_by, source_system,
			carrier_verification, expected_provider_plan, expected_provider_billing_code,
			catalogue_mapping_fingerprint, catalogue_mapping_verified_at, carrier_codes_verified_at
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4, $5,
			$6::uuid, $7::uuid, NULLIF($8,'')::uuid, $9::uuid, $10::uuid, $11::uuid, $12,
			$13, $14, $15, $16::jsonb,
			$17, $18, $19, $20,
			$21, $22, $23,
			$24, $25, $26,
			$27, $28, $29, $29, 'RETAIL_ORDER_ACTIVATION',
			NULLIF($30, ''), $31, $32,
			$33, $34, $35
		) RETURNING version, created_at, updated_at`,
		a.ActivationID, a.TenantID, a.BrandID, a.ExternalOrderReference, a.RequestFingerprint,
		a.OrderID, a.ProvisioningID, a.SIMID, a.CustomerID, a.AccountID, a.ProductID, a.SIMType,
		a.PlanReference, a.BillingReference, a.PostalCode, address,
		a.PaymentProvider, a.PaymentAuthorizationRef, a.PaymentAmountMinor, a.PaymentCurrency,
		a.Status, a.NextCheckAt, a.DeadlineAt,
		a.CountryCode, a.JurisdictionCode, a.DataResidencyRegion,
		a.CorrelationID, a.TraceID, a.CreatedBy,
		a.CarrierVerification, a.ExpectedProviderPlan, a.ExpectedProviderBillingCode,
		a.CatalogueMappingFingerprint, a.CatalogueMappingVerifiedAt, a.CarrierCodesVerifiedAt,
	).Scan(&a.Version, &a.CreatedAt, &a.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_order_activation_payment_authorization" {
		return activation.ErrPaymentReferenceReused
	}
	if err != nil {
		return fmt.Errorf("create order activation: %w", err)
	}
	return nil
}

func (r *activationRepository) Get(ctx context.Context, tenantID, activationID string) (*activation.Activation, error) {
	return scanActivation(GetQueryer(ctx, r.pool).QueryRow(ctx,
		`SELECT `+activationColumns+activationFrom+`
		 WHERE a.tenant_id = $1::uuid AND a.activation_id = $2::uuid`, tenantID, activationID))
}

// ListActive pages through the tenant's live lines, ordered by id, for
// reconciliation against the carrier: those ZoikoNex activated and those it
// adopted (000016), not one since turned off. Only what identifies the line and
// its plan is filled in.
func (r *activationRepository) ListActive(ctx context.Context, tenantID, afterID string, limit int) ([]*activation.Activation, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT id::text, tenant_id::text, brand_id::text, msisdn, iccid, plan_reference, since FROM (
			SELECT a.activation_id AS id, a.tenant_id, a.brand_id, a.msisdn, COALESCE(s.iccid, '') AS iccid, a.plan_reference, a.confirmed_at AS since`+activationFrom+`
			 WHERE a.tenant_id = $1::uuid AND a.status = 'ACTIVE' AND s.status IS DISTINCT FROM 'TERMINATED'
			UNION ALL
			SELECT l.adopted_line_id, l.tenant_id, l.brand_id, s.msisdn, s.iccid, l.plan_reference, COALESCE(l.activated_on::timestamptz, l.created_at)
			  FROM ordering.adopted_lines l JOIN ordering.sim_records s ON s.tenant_id = l.tenant_id AND s.sim_id = l.sim_id
			 WHERE l.tenant_id = $1::uuid AND l.status = 'ACTIVE' AND s.status <> 'TERMINATED'
		) lines WHERE ($2 = '' OR id > NULLIF($2, '')::uuid) ORDER BY id LIMIT $3`, tenantID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list live lines: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*activation.Activation, error) {
		var a activation.Activation
		err := row.Scan(&a.ActivationID, &a.TenantID, &a.BrandID, &a.MSISDN, &a.ICCID, &a.PlanReference, &a.ConfirmedAt)
		return &a, err
	})
}

func (r *activationRepository) GetByExternalReference(ctx context.Context, tenantID, brandID, ref string) (*activation.Activation, error) {
	return scanActivation(GetQueryer(ctx, r.pool).QueryRow(ctx,
		`SELECT `+activationColumns+activationFrom+`
		 WHERE a.tenant_id = $1::uuid AND a.brand_id = $2::uuid AND a.external_order_reference = $3`,
		tenantID, brandID, ref))
}

func (r *activationRepository) GetForUpdate(ctx context.Context, tenantID, activationID string) (*activation.Activation, error) {
	return scanActivation(GetQueryer(ctx, r.pool).QueryRow(ctx,
		`SELECT `+activationColumns+activationFrom+`
		 WHERE a.tenant_id = $1::uuid AND a.activation_id = $2::uuid
		 FOR UPDATE OF a`, tenantID, activationID))
}

func (r *activationRepository) Update(ctx context.Context, a *activation.Activation) error {
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		UPDATE ordering.order_activations SET
			status = $3, provider_status = $4, provider_transaction_id = $5, provider_result_code = $6,
			confirmed_by = $7, msisdn = $8, failure_code = $9, failure_reason = $10,
			checks = $11, next_check_at = $12, submitted_at = $13, confirmed_at = $14,
			sim_id = NULLIF($15,'')::uuid,
			updated_by = $16, updated_at = NOW(), version = version + 1
		WHERE tenant_id = $1::uuid AND activation_id = $2::uuid AND version = $17
		RETURNING version, updated_at`,
		a.TenantID, a.ActivationID,
		a.Status, a.ProviderStatus, a.ProviderTransactionID, a.ProviderResultCode,
		a.ConfirmedBy, a.MSISDN, a.FailureCode, a.FailureReason,
		a.Checks, a.NextCheckAt, a.SubmittedAt, a.ConfirmedAt,
		a.SIMID, a.UpdatedBy, a.Version,
	).Scan(&a.Version, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return activation.ErrVersionConflict
	}
	if err != nil {
		return fmt.Errorf("update order activation: %w", err)
	}
	return nil
}

// ClaimDue is the confirmation worker's only cross-tenant read: it returns
// (tenant_id, activation_id) pairs, and every later read and write of each
// record is scoped to that record's own tenant.
func (r *activationRepository) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*activation.Activation, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		WITH due AS (
			SELECT activation_id
			  FROM ordering.order_activations
			 WHERE status IN ('SIM_RESERVED','SUBMITTED','REQUIRES_ATTENTION')
			   AND next_check_at <= $1
			 ORDER BY next_check_at
			 LIMIT $3
			   FOR UPDATE SKIP LOCKED
		)
		UPDATE ordering.order_activations a
		   SET next_check_at = $1 + make_interval(secs => $2)
		  FROM due
		 WHERE a.activation_id = due.activation_id
		RETURNING a.tenant_id::text, a.activation_id::text`,
		now, lease.Seconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("claim due activations: %w", err)
	}
	type ref struct{ tenant, id string }
	var refs []ref
	for rows.Next() {
		var x ref
		if err := rows.Scan(&x.tenant, &x.id); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*activation.Activation, 0, len(refs))
	for _, x := range refs {
		a, err := r.Get(ctx, x.tenant, x.id)
		if err != nil {
			return nil, err
		}
		if a != nil {
			out = append(out, a)
		}
	}
	return out, nil
}

func (r *activationRepository) ReserveSIM(ctx context.Context, res activation.SIMReservation) (*activation.ReservedSIM, error) {
	var out activation.ReservedSIM
	err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		UPDATE ordering.sim_records s
		   SET status = 'ASSIGNED', order_id = NULLIF($5,'')::uuid, provisioning_id = NULLIF($6,'')::uuid,
		       assigned_customer_id = $7::uuid, assigned_account_id = NULLIF($8,'')::uuid,
		       reserved_at = NOW(), updated_at = NOW(), updated_by = $9, version = s.version + 1
		 WHERE s.tenant_id = $1::uuid
		   AND s.sim_id = (
		       SELECT sim_id FROM ordering.sim_records
		        WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND sim_type = $3
		          AND status = 'INVENTORY' AND provider_verification = 'VERIFIED'
		          AND deleted_at IS NULL
		          -- A SIM still tied to a customer, subscriber, order or number is
		          -- not free stock, whatever its status says.
		          AND assigned_customer_id IS NULL AND assigned_account_id IS NULL
		          AND assigned_subscriber_id IS NULL AND order_id IS NULL
		          AND provisioning_id IS NULL AND msisdn = ''
		          AND ($4 = '' OR iccid = $4)
		          -- Custody (migration 000010): never a returned, lost,
		          -- quarantined or retired SIM. Unnamed stock only from what the
		          -- brand holds (or has not recorded yet); a SIM the customer names
		          -- may already be with them (shipped, activated later).
		          AND (custody_state IN ('UNRECORDED','IN_STOCK')
		               OR ($4 <> '' AND custody_state IN ('DISPATCHED','WITH_CUSTOMER')))
		          -- A SIM sent to one customer is never put on another's line.
		          AND NOT EXISTS (SELECT 1 FROM ordering.sim_shipments p
		                           WHERE p.tenant_id = $1::uuid AND p.sim_id = sim_records.sim_id
		                             AND p.status IN ('SENT','DELIVERED') AND p.customer_id <> $7::uuid)
		        ORDER BY created_at, sim_id
		        LIMIT 1
		          FOR UPDATE SKIP LOCKED)
		RETURNING s.sim_id::text, s.iccid`,
		res.TenantID, res.BrandID, res.SIMType, res.ICCID,
		res.OrderID, res.ProvisioningID, res.CustomerID, res.AccountID, res.Actor,
	).Scan(&out.SIMID, &out.ICCID)
	if errors.Is(err, pgx.ErrNoRows) {
		if res.ICCID != "" {
			return nil, activation.ErrSIMNotAvailable
		}
		return nil, activation.ErrNoSIMAvailable
	}
	if err != nil {
		return nil, fmt.Errorf("reserve SIM: %w", err)
	}
	return &out, nil
}

func (r *activationRepository) ActivateSIM(ctx context.Context, tenantID, simID, msisdn, evidenceRef, actor string) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		UPDATE ordering.sim_records
		   SET status = 'ACTIVATED', msisdn = $3, evidence_id = $4,
		       updated_at = NOW(), updated_by = $5, version = version + 1
		 WHERE tenant_id = $1::uuid AND sim_id = $2::uuid AND status = 'ASSIGNED'`,
		tenantID, simID, msisdn, evidenceRef, actor)
	if err != nil {
		return fmt.Errorf("activate SIM: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("activate SIM: the SIM is not reserved")
	}
	return nil
}

func (r *activationRepository) ReleaseSIM(ctx context.Context, tenantID, simID string, keepVerified bool, actor string) error {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		UPDATE ordering.sim_records
		   SET status = 'INVENTORY', order_id = NULL, provisioning_id = NULL,
		       assigned_customer_id = NULL, assigned_account_id = NULL, reserved_at = NULL,
		       provider_verification = CASE WHEN $3 THEN provider_verification ELSE 'UNVERIFIED' END,
		       provider_verified_at = CASE WHEN $3 THEN provider_verified_at ELSE NULL END,
		       updated_at = NOW(), updated_by = $4, version = version + 1
		 WHERE tenant_id = $1::uuid AND sim_id = $2::uuid AND status = 'ASSIGNED'`,
		tenantID, simID, keepVerified, actor)
	if err != nil {
		return fmt.Errorf("release SIM: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("release SIM: the SIM is not reserved")
	}
	return nil
}

// iccidKeySQL is the ICCID identity uq_sim_records_iccid_global (migration
// 000011) holds unique: the ICCID without spaces and dashes, upper-cased.
func iccidKeySQL(col string) string {
	return "upper(regexp_replace(" + col + ", '[[:space:]-]', '', 'g'))"
}

// ImportSIMs adds the SIMs in one statement, in ascending ICCID order, and
// lets uq_sim_records_iccid_global decide who holds each ICCID: ON CONFLICT
// DO NOTHING (no target, so a conflict on the per-tenant or the global index
// is skipped, never an error). An insert that meets another transaction's
// uncommitted insert of the same ICCID waits for it, then skips or inserts.
// Every import inserts in ascending order, so two never wait on each other.
// No per-ICCID lock is taken: the work is bounded by the rows, not by
// PostgreSQL's lock table.
func (r *activationRepository) ImportSIMs(ctx context.Context, tenantID, brandID, batchRef, jurisdiction, actor string,
	sims []activation.InventorySIM) (activation.ImportOutcome, error) {
	out := activation.ImportOutcome{AlreadyHeld: []string{}, HeldElsewhere: []string{}}
	if len(sims) == 0 {
		return out, nil
	}
	db := GetQueryer(ctx, r.pool)
	iccids, eids, types := make([]string, len(sims)), make([]string, len(sims)), make([]string, len(sims))
	for i, s := range sims {
		iccids[i], eids[i], types[i] = s.ICCID, s.EID, s.SIMType
	}
	rows, err := db.Query(ctx, `
		INSERT INTO ordering.sim_records (
			tenant_id, brand_id, iccid, eid, sim_type, status, jurisdiction_code,
			provider_verification, import_batch_ref, source_system, created_by, updated_by
		)
		SELECT $1::uuid, $2::uuid, x.iccid, x.eid, x.sim_type, 'INVENTORY', $6, 'UNVERIFIED', $7, 'SIM_IMPORT', $8, $8
		  FROM unnest($3::text[], $4::text[], $5::text[]) AS x(iccid, eid, sim_type)
		 ORDER BY x.iccid
		ON CONFLICT DO NOTHING
		RETURNING iccid`,
		tenantID, brandID, iccids, eids, types, jurisdiction, batchRef, actor)
	if err != nil {
		return out, fmt.Errorf("import SIMs: %w", err)
	}
	inserted := map[string]bool{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return out, err
		}
		inserted[s] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("import SIMs: %w", err)
	}
	out.Added = len(inserted)
	var skipped []string
	for _, s := range iccids {
		if !inserted[s] {
			skipped = append(skipped, s)
		}
	}
	if len(skipped) == 0 {
		return out, nil
	}
	// Every skipped ICCID now has a committed holder (or one written earlier
	// in this transaction): the insert waited for any in-flight one.
	mine, err := r.holders(ctx, tenantID, brandID, skipped)
	if err != nil {
		return out, err
	}
	for _, s := range skipped {
		owner, ok := mine[s]
		switch {
		case !ok:
			return out, fmt.Errorf("import SIMs: an ICCID conflict has no holder")
		case owner == holderThisBrand:
			out.AlreadyHeld = append(out.AlreadyHeld, s)
		default:
			out.HeldElsewhere = append(out.HeldElsewhere, s)
		}
	}
	return out, nil
}

const (
	holderThisBrand   = "BRAND"
	holderOtherBrand  = "OTHER_BRAND"
	holderOtherTenant = "OTHER_TENANT"
)

// holders maps each given ICCID that a SIM record holds (under the same
// identity as uq_sim_records_iccid_global) to who holds it, relative to the
// caller's tenant and brand.
func (r *activationRepository) holders(ctx context.Context, tenantID, brandID string, iccids []string) (map[string]string, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT x.iccid,
		       CASE WHEN s.tenant_id <> $1::uuid THEN '`+holderOtherTenant+`'
		            WHEN s.brand_id <> $2::uuid THEN '`+holderOtherBrand+`'
		            ELSE '`+holderThisBrand+`' END
		  FROM unnest($3::text[]) AS x(iccid)
		  JOIN ordering.sim_records s ON `+iccidKeySQL("s.iccid")+` = `+iccidKeySQL("x.iccid"),
		tenantID, brandID, iccids)
	if err != nil {
		return nil, fmt.Errorf("check SIM ownership: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var iccid, holder string
		if err := rows.Scan(&iccid, &holder); err != nil {
			return nil, err
		}
		out[iccid] = holder
	}
	return out, rows.Err()
}

// HeldElsewhere reports which ICCIDs another tenant holds and which another
// brand of this tenant holds. It discloses only that, never which tenant or
// brand: one physical SIM must not be stock for two brands.
func (r *activationRepository) HeldElsewhere(ctx context.Context, tenantID, brandID string, iccids []string) ([]string, []string, error) {
	if len(iccids) == 0 {
		return nil, nil, nil
	}
	held, err := r.holders(ctx, tenantID, brandID, iccids)
	if err != nil {
		return nil, nil, err
	}
	var otherTenant, otherBrand []string
	for _, s := range iccids {
		switch held[s] {
		case holderOtherTenant:
			otherTenant = append(otherTenant, s)
		case holderOtherBrand:
			otherBrand = append(otherBrand, s)
		}
	}
	return otherTenant, otherBrand, nil
}

func (r *activationRepository) VerifySIM(ctx context.Context, tenantID, brandID string, v activation.SIMVerification, actor string) (bool, error) {
	tag, err := GetQueryer(ctx, r.pool).Exec(ctx, `
		UPDATE ordering.sim_records
		   SET provider_verification = $4, provider_verified_at = NOW(), provider_verified_by = $6,
		       provider_verification_ref = $5, updated_at = NOW(), updated_by = $6, version = version + 1
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND iccid = $3
		   AND status = 'INVENTORY' AND deleted_at IS NULL`,
		tenantID, brandID, v.ICCID, v.Result, v.Reference, actor)
	if err != nil {
		return false, fmt.Errorf("record SIM verification: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *activationRepository) Figures(ctx context.Context, tenantID, brandID string, start, end time.Time) (*activation.Figures, error) {
	f := &activation.Figures{}
	if err := GetQueryer(ctx, r.pool).QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE status = 'ACTIVATED' AND NOT internal), COUNT(*) FILTER (WHERE status = 'SUSPENDED' AND NOT internal),
		       COUNT(*) FILTER (WHERE status = 'INVENTORY'), COUNT(*) FILTER (WHERE status IN ('ACTIVATED','SUSPENDED') AND internal)
		  FROM (SELECT status, `+internalLine+` AS internal FROM ordering.sim_records s
		         WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND deleted_at IS NULL) lines`,
		tenantID, brandID).Scan(&f.LinesActive, &f.LinesSuspended, &f.SIMsInStock, &f.LinesInternal); err != nil {
		return nil, fmt.Errorf("count lines: %w", err)
	}
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT to_char(at AT TIME ZONE 'UTC', 'YYYY-MM'), SUM(orders)::bigint, SUM(new_lines)::bigint FROM (
			SELECT created_at AS at, 1 AS orders, 0 AS new_lines FROM ordering.orders WHERE tenant_id = $1::uuid AND brand_id = $2::uuid
			UNION ALL
			SELECT confirmed_at, 0, 1 FROM ordering.order_activations s WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND status = 'ACTIVE' AND NOT `+internalLine+`
		) facts WHERE at >= $3 AND at < $4 GROUP BY 1 ORDER BY 1`, tenantID, brandID, start, end)
	if err != nil {
		return nil, fmt.Errorf("count orders by month: %w", err)
	}
	f.Months, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (m activation.MonthOrders, err error) {
		return m, row.Scan(&m.Month, &m.Orders, &m.NewLines)
	})
	return f, err
}

func (r *activationRepository) InventorySummary(ctx context.Context, tenantID, brandID string) ([]activation.InventorySummary, error) {
	rows, err := GetQueryer(ctx, r.pool).Query(ctx, `
		SELECT status, provider_verification, sim_type, COUNT(*)
		  FROM ordering.sim_records
		 WHERE tenant_id = $1::uuid AND brand_id = $2::uuid AND deleted_at IS NULL
		 GROUP BY status, provider_verification, sim_type
		 ORDER BY status, provider_verification, sim_type`, tenantID, brandID)
	if err != nil {
		return nil, fmt.Errorf("SIM inventory summary: %w", err)
	}
	defer rows.Close()
	out := []activation.InventorySummary{}
	for rows.Next() {
		var s activation.InventorySummary
		if err := rows.Scan(&s.Status, &s.Verification, &s.SIMType, &s.Count); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
