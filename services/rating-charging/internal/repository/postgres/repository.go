package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zoiko/zoikonex/services/rating-charging/internal/domain/rating"
)

type Accumulation struct {
	AccumulationID          string
	TenantID                string
	BrandID                 string
	DataResidencyRegion     string
	AccountID               string
	CustomerID              string
	BillCycleID             string
	TotalAmountMinorUnits   int64
	CurrencyCode            string
	ChargeCount             int
	Status                  string
	CycleStartAt            time.Time
	CycleEndAt              *time.Time
	ClosedAt                *time.Time
	Version                 int
	CorrelationID           string
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

type RatingRepository interface {
	GetBalanceAccount(ctx context.Context, tenantID, subscriberID string) (*rating.BalanceAccount, error)
	CreateBalanceAccount(ctx context.Context, ba *rating.BalanceAccount) error
	UpdateBalanceAccount(ctx context.Context, ba *rating.BalanceAccount) error

	CreateOCSReservation(ctx context.Context, res *rating.OCSReservation) error
	UpdateOCSReservation(ctx context.Context, res *rating.OCSReservation) error
	GetOCSReservation(ctx context.Context, tenantID, reservationID string) (*rating.OCSReservation, error)
	GetOCSReservationByIdempotencyKey(ctx context.Context, tenantID, key string) (*rating.OCSReservation, error)
	// ListExpiredReservations returns RESERVED/AUTHORISED reservations whose
	// expires_at has passed, so their held funds can be released (OCS timeout).
	ListExpiredReservations(ctx context.Context, limit int) ([]*rating.OCSReservation, error)

	CreateRatedCharge(ctx context.Context, rc *rating.RatedCharge) error

	GetAccumulation(ctx context.Context, tenantID, billCycleID, accountID string) (*Accumulation, error)
	CreateAccumulation(ctx context.Context, acc *Accumulation) error
	UpdateAccumulation(ctx context.Context, acc *Accumulation) error

	CreateOutbox(ctx context.Context, aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID string) error
	GetPending(ctx context.Context, limit int) ([]OutboxMessage, error)
	MarkProcessed(ctx context.Context, id string) error
}

type OutboxMessage struct {
	ID            string
	AggregateType string
	AggregateID   string
	EventType     string
	PayloadJSON   []byte
}

type ratingRepository struct {
	pool *pgxpool.Pool
}

func NewRatingRepository(pool *pgxpool.Pool) RatingRepository {
	return &ratingRepository{pool: pool}
}

func (r *ratingRepository) GetBalanceAccount(ctx context.Context, tenantID, subscriberID string) (*rating.BalanceAccount, error) {
	queryer := GetQueryer(ctx, r.pool)
	row := queryer.QueryRow(ctx, `
		SELECT
			balance_account_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			subscriber_id, account_id, customer_id, product_id,
			balance_minor_units, reserved_minor_units, currency_code,
			allowance_type, allowance_total, allowance_used, allowance_reserved,
			status, version, created_at, updated_at
		FROM rating.balance_accounts
		WHERE tenant_id = $1 AND subscriber_id = $2
	`, tenantID, subscriberID)

	var ba rating.BalanceAccount
	var jCode, pID sql.NullString
	var allowanceType sql.NullString
	var allowanceTotal, allowanceUsed, allowanceReserved sql.NullInt64

	err := row.Scan(
		&ba.BalanceAccountID, &ba.TenantID, &ba.BrandID, &ba.DataResidencyRegion, &jCode,
		&ba.SubscriberID, &ba.AccountID, &ba.CustomerID, &pID,
		&ba.BalanceMinorUnits, &ba.ReservedMinorUnits, &ba.CurrencyCode,
		&allowanceType, &allowanceTotal, &allowanceUsed, &allowanceReserved,
		&ba.Status, &ba.Version, &ba.CreatedAt, &ba.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("postgres.GetBalanceAccount: %w", err)
	}

	ba.JurisdictionCode = jCode.String
	ba.ProductID = pID.String
	ba.AllowanceType = allowanceType.String
	ba.AllowanceTotal = allowanceTotal.Int64
	ba.AllowanceUsed = allowanceUsed.Int64
	ba.AllowanceReserved = allowanceReserved.Int64

	return &ba, nil
}

func (r *ratingRepository) CreateBalanceAccount(ctx context.Context, ba *rating.BalanceAccount) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO rating.balance_accounts (
			balance_account_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			subscriber_id, account_id, customer_id, product_id,
			balance_minor_units, reserved_minor_units, currency_code,
			allowance_type, allowance_total, allowance_used, allowance_reserved,
			status, version, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, 1, NOW(), NOW()
		)
	`,
		ba.BalanceAccountID, ba.TenantID, ba.BrandID, ba.DataResidencyRegion, nullString(ba.JurisdictionCode),
		ba.SubscriberID, ba.AccountID, ba.CustomerID, nullString(ba.ProductID),
		ba.BalanceMinorUnits, ba.ReservedMinorUnits, ba.CurrencyCode,
		nullString(ba.AllowanceType), ba.AllowanceTotal, ba.AllowanceUsed, ba.AllowanceReserved,
		ba.Status,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateBalanceAccount: %w", err)
	}
	return nil
}

func (r *ratingRepository) UpdateBalanceAccount(ctx context.Context, ba *rating.BalanceAccount) error {
	queryer := GetQueryer(ctx, r.pool)
	res, err := queryer.Exec(ctx, `
		UPDATE rating.balance_accounts
		SET
			balance_minor_units = $3,
			reserved_minor_units = $4,
			allowance_used = $5,
			allowance_reserved = $6,
			status = $7,
			version = version + 1,
			updated_at = NOW()
		WHERE tenant_id = $1 AND balance_account_id = $2 AND version = $8
	`,
		ba.TenantID, ba.BalanceAccountID, ba.BalanceMinorUnits, ba.ReservedMinorUnits,
		ba.AllowanceUsed, ba.AllowanceReserved, ba.Status, ba.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.UpdateBalanceAccount: %w", err)
	}
	if res.RowsAffected() == 0 {
		return rating.ErrVersionConflict
	}
	return nil
}

func (r *ratingRepository) CreateOCSReservation(ctx context.Context, res *rating.OCSReservation) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO rating.ocs_reservations (
			reservation_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			balance_account_id, subscriber_id, account_id, customer_id, product_id, catalog_version_id,
			reserved_minor_units, debited_minor_units, currency_code, rounding_policy_id,
			reserved_allowance, used_allowance, allowance_type,
			status, idempotency_key, reserved_at, expires_at, debited_at, refunded_at,
			policy_version_id, evidence_id, correlation_id, causation_id, trace_id, version, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, NOW(), NOW()
		)
	`,
		res.ReservationID, res.TenantID, res.BrandID, res.DataResidencyRegion, nullString(res.JurisdictionCode),
		res.BalanceAccountID, res.SubscriberID, res.AccountID, res.CustomerID, nullUUID(res.ProductID), res.CatalogVersionID,
		res.ReservedMinorUnits, res.DebitedMinorUnits, res.CurrencyCode, res.RoundingPolicyID,
		res.ReservedAllowance, res.UsedAllowance, nullString(res.AllowanceType),
		res.Status, res.IdempotencyKey, res.ReservedAt, res.ExpiresAt, res.DebitedAt, res.RefundedAt,
		res.PolicyVersionID, res.EvidenceID, res.CorrelationID, res.CausationID, res.TraceID, res.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateOCSReservation: %w", err)
	}
	return nil
}

func (r *ratingRepository) UpdateOCSReservation(ctx context.Context, res *rating.OCSReservation) error {
	queryer := GetQueryer(ctx, r.pool)
	cmd, err := queryer.Exec(ctx, `
		UPDATE rating.ocs_reservations
		SET
			status = $3,
			debited_minor_units = $4,
			debited_at = $5,
			refunded_at = $6,
			expires_at = $7,
			evidence_id = $8,
			causation_id = $9,
			version = version + 1,
			updated_at = NOW()
		WHERE tenant_id = $1 AND reservation_id = $2 AND version = $10
	`,
		res.TenantID, res.ReservationID, res.Status, res.DebitedMinorUnits,
		res.DebitedAt, res.RefundedAt, res.ExpiresAt, res.EvidenceID, res.CausationID, res.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.UpdateOCSReservation: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return rating.ErrVersionConflict
	}
	return nil
}

func (r *ratingRepository) GetOCSReservation(ctx context.Context, tenantID, reservationID string) (*rating.OCSReservation, error) {
	queryer := GetQueryer(ctx, r.pool)
	row := queryer.QueryRow(ctx, `
		SELECT
			reservation_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			balance_account_id, subscriber_id, account_id, customer_id, product_id, catalog_version_id,
			reserved_minor_units, debited_minor_units, currency_code, rounding_policy_id,
			reserved_allowance, used_allowance, allowance_type,
			status, idempotency_key, reserved_at, expires_at, debited_at, refunded_at,
			policy_version_id, evidence_id, correlation_id, causation_id, trace_id, version, created_at, updated_at
		FROM rating.ocs_reservations
		WHERE tenant_id = $1 AND reservation_id = $2
	`, tenantID, reservationID)

	return scanReservation(row)
}

func (r *ratingRepository) GetOCSReservationByIdempotencyKey(ctx context.Context, tenantID, key string) (*rating.OCSReservation, error) {
	queryer := GetQueryer(ctx, r.pool)
	row := queryer.QueryRow(ctx, `
		SELECT
			reservation_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			balance_account_id, subscriber_id, account_id, customer_id, product_id, catalog_version_id,
			reserved_minor_units, debited_minor_units, currency_code, rounding_policy_id,
			reserved_allowance, used_allowance, allowance_type,
			status, idempotency_key, reserved_at, expires_at, debited_at, refunded_at,
			policy_version_id, evidence_id, correlation_id, causation_id, trace_id, version, created_at, updated_at
		FROM rating.ocs_reservations
		WHERE tenant_id = $1 AND idempotency_key = $2
	`, tenantID, key)

	return scanReservation(row)
}

func (r *ratingRepository) ListExpiredReservations(ctx context.Context, limit int) ([]*rating.OCSReservation, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `
		SELECT
			reservation_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			balance_account_id, subscriber_id, account_id, customer_id, product_id, catalog_version_id,
			reserved_minor_units, debited_minor_units, currency_code, rounding_policy_id,
			reserved_allowance, used_allowance, allowance_type,
			status, idempotency_key, reserved_at, expires_at, debited_at, refunded_at,
			policy_version_id, evidence_id, correlation_id, causation_id, trace_id, version, created_at, updated_at
		FROM rating.ocs_reservations
		WHERE status IN ('RESERVED', 'AUTHORISED')
		  AND expires_at IS NOT NULL
		  AND expires_at < now()
		ORDER BY expires_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres.ListExpiredReservations: %w", err)
	}
	defer rows.Close()

	var out []*rating.OCSReservation
	for rows.Next() {
		res, err := scanReservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, rows.Err()
}

func (r *ratingRepository) CreateRatedCharge(ctx context.Context, rc *rating.RatedCharge) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO rating.rated_charges (
			rated_charge_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			normalised_usage_id, raw_record_id, subscriber_id, account_id, customer_id, product_id,
			catalog_version_id, rating_rule_version_id, amount_minor_units, currency_code, rounding_policy_id,
			net_amount_minor_units, tax_amount_minor_units, gross_amount_minor_units,
			usage_type, quantity, quantity_unit, tax_category, partner_cost_reference,
			usage_occurred_at, rated_at, bill_cycle_id, bill_cycle_accumulation_id,
			policy_version_id, evidence_id, correlation_id, causation_id, trace_id, version, created_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, NOW()
		)
	`,
		rc.RatedChargeID, rc.TenantID, rc.BrandID, rc.DataResidencyRegion, rc.JurisdictionCode,
		rc.NormalisedUsageID, rc.RawRecordID, rc.SubscriberID, rc.AccountID, rc.CustomerID, rc.ProductID,
		rc.CatalogVersionID, nullString(rc.RatingRuleVersionID), rc.AmountMinorUnits, rc.CurrencyCode, rc.RoundingPolicyID,
		rc.NetAmountMinorUnits, rc.TaxAmountMinorUnits, rc.GrossAmountMinorUnits,
		rc.UsageType, rc.Quantity, rc.QuantityUnit, nullString(rc.TaxCategory), nullString(rc.PartnerCostReference),
		rc.UsageOccurredAt, rc.RatedAt, nullUUID(rc.BillCycleID), nullUUID(rc.BillCycleAccumulationID),
		rc.PolicyVersionID, rc.EvidenceID, rc.CorrelationID, rc.CausationID, rc.TraceID, rc.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateRatedCharge: %w", err)
	}
	return nil
}

func (r *ratingRepository) GetAccumulation(ctx context.Context, tenantID, billCycleID, accountID string) (*Accumulation, error) {
	queryer := GetQueryer(ctx, r.pool)
	row := queryer.QueryRow(ctx, `
		SELECT
			accumulation_id, tenant_id, brand_id, data_residency_region,
			account_id, customer_id, bill_cycle_id, total_amount_minor_units,
			currency_code, charge_count, status, cycle_start_at, cycle_end_at, closed_at,
			version, correlation_id, created_at, updated_at
		FROM rating.bill_cycle_accumulations
		WHERE tenant_id = $1 AND bill_cycle_id = $2 AND account_id = $3
	`, tenantID, billCycleID, accountID)

	var acc Accumulation
	err := row.Scan(
		&acc.AccumulationID, &acc.TenantID, &acc.BrandID, &acc.DataResidencyRegion,
		&acc.AccountID, &acc.CustomerID, &acc.BillCycleID, &acc.TotalAmountMinorUnits,
		&acc.CurrencyCode, &acc.ChargeCount, &acc.Status, &acc.CycleStartAt, &acc.CycleEndAt, &acc.ClosedAt,
		&acc.Version, &acc.CorrelationID, &acc.CreatedAt, &acc.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("postgres.GetAccumulation: %w", err)
	}
	return &acc, nil
}

func (r *ratingRepository) CreateAccumulation(ctx context.Context, acc *Accumulation) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO rating.bill_cycle_accumulations (
			accumulation_id, tenant_id, brand_id, data_residency_region,
			account_id, customer_id, bill_cycle_id, total_amount_minor_units,
			currency_code, charge_count, status, cycle_start_at, cycle_end_at, closed_at,
			version, correlation_id, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 1, $15, NOW(), NOW()
		)
	`,
		acc.AccumulationID, acc.TenantID, acc.BrandID, acc.DataResidencyRegion,
		acc.AccountID, acc.CustomerID, acc.BillCycleID, acc.TotalAmountMinorUnits,
		acc.CurrencyCode, acc.ChargeCount, acc.Status, acc.CycleStartAt, acc.CycleEndAt, acc.ClosedAt,
		acc.CorrelationID,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateAccumulation: %w", err)
	}
	return nil
}

func (r *ratingRepository) UpdateAccumulation(ctx context.Context, acc *Accumulation) error {
	queryer := GetQueryer(ctx, r.pool)
	res, err := queryer.Exec(ctx, `
		UPDATE rating.bill_cycle_accumulations
		SET
			total_amount_minor_units = $3,
			charge_count = $4,
			status = $5,
			closed_at = $6,
			version = version + 1,
			updated_at = NOW()
		WHERE tenant_id = $1 AND accumulation_id = $2 AND version = $7
	`,
		acc.TenantID, acc.AccumulationID, acc.TotalAmountMinorUnits, acc.ChargeCount,
		acc.Status, acc.ClosedAt, acc.Version,
	)
	if err != nil {
		return fmt.Errorf("postgres.UpdateAccumulation: %w", err)
	}
	if res.RowsAffected() == 0 {
		return rating.ErrVersionConflict
	}
	return nil
}

func (r *ratingRepository) CreateOutbox(ctx context.Context, aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID string) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		INSERT INTO rating.outbox (
			aggregate_type, aggregate_id, event_type, payload_json, status, tenant_id, brand_id, created_at
		) VALUES (
			$1, $2, $3, $4, 'PENDING', $5, $6, NOW()
		)
	`,
		aggregateType, aggregateID, eventType, payloadJSON, tenantID, brandID,
	)
	if err != nil {
		return fmt.Errorf("postgres.CreateOutbox: %w", err)
	}
	return nil
}

func (r *ratingRepository) GetPending(ctx context.Context, limit int) ([]OutboxMessage, error) {
	queryer := GetQueryer(ctx, r.pool)
	rows, err := queryer.Query(ctx, `
		SELECT id::text, aggregate_type, aggregate_id::text, event_type, payload_json
		FROM rating.outbox
		WHERE status = 'PENDING'
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres.GetPending: %w", err)
	}
	defer rows.Close()

	var msgs []OutboxMessage
	for rows.Next() {
		var m OutboxMessage
		if err := rows.Scan(&m.ID, &m.AggregateType, &m.AggregateID, &m.EventType, &m.PayloadJSON); err != nil {
			return nil, fmt.Errorf("postgres.GetPending scan: %w", err)
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres.GetPending rows: %w", err)
	}
	return msgs, nil
}

func (r *ratingRepository) MarkProcessed(ctx context.Context, id string) error {
	queryer := GetQueryer(ctx, r.pool)
	_, err := queryer.Exec(ctx, `
		UPDATE rating.outbox
		SET status = 'PROCESSED', processed_at = NOW()
		WHERE id = $1::uuid
	`, id)
	if err != nil {
		return fmt.Errorf("postgres.MarkProcessed: %w", err)
	}
	return nil
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func scanReservation(row pgx.Row) (*rating.OCSReservation, error) {
	var res rating.OCSReservation
	var jCode, pID, pVersion, eID, corrID, causID, tID sql.NullString
	var allowanceType sql.NullString
	var reservedAllowance, usedAllowance sql.NullInt64

	err := row.Scan(
		&res.ReservationID, &res.TenantID, &res.BrandID, &res.DataResidencyRegion, &jCode,
		&res.BalanceAccountID, &res.SubscriberID, &res.AccountID, &res.CustomerID, &pID, &res.CatalogVersionID,
		&res.ReservedMinorUnits, &res.DebitedMinorUnits, &res.CurrencyCode, &res.RoundingPolicyID,
		&reservedAllowance, &usedAllowance, &allowanceType,
		&res.Status, &res.IdempotencyKey, &res.ReservedAt, &res.ExpiresAt, &res.DebitedAt, &res.RefundedAt,
		&pVersion, &eID, &corrID, &causID, &tID, &res.Version, &res.CreatedAt, &res.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("postgres.scanReservation: %w", err)
	}

	res.JurisdictionCode = jCode.String
	res.ProductID = pID.String
	res.PolicyVersionID = pVersion.String
	res.EvidenceID = eID.String
	res.CorrelationID = corrID.String
	res.CausationID = causID.String
	res.TraceID = tID.String
	res.AllowanceType = allowanceType.String
	if reservedAllowance.Valid {
		res.ReservedAllowance = &reservedAllowance.Int64
	}
	if usedAllowance.Valid {
		res.UsedAllowance = &usedAllowance.Int64
	}

	return &res, nil
}
