package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/payments/internal/domain/payment"
)

const zeroUUID = "00000000-0000-0000-0000-000000000000"

type paymentRepository struct {
	pool *pgxpool.Pool
}

func NewPaymentRepository(pool *pgxpool.Pool) payment.Repository {
	return &paymentRepository{pool: pool}
}

func (r *paymentRepository) Create(ctx context.Context, pi *payment.PaymentIntent) error {
	db := GetQueryer(ctx, r.pool)

	if pi.DataResidencyRegion == "" {
		pi.DataResidencyRegion = "us-east-1"
	}
	if pi.Version == 0 {
		pi.Version = 1
	}

	fxRateID, fxSource, fxBase, fxTarget, fxValue := "", "", "", "", ""
	var fxTS *time.Time
	if pi.FX != nil {
		fxRateID, fxSource = pi.FX.RateID, pi.FX.RateSource
		fxBase, fxTarget, fxValue = pi.FX.BaseCurrency, pi.FX.TargetCurrency, pi.FX.RateValue
		if !pi.FX.RateTimestamp.IsZero() {
			fxTS = &pi.FX.RateTimestamp
		}
	}

	query := `
		INSERT INTO payments.payment_intents (
			payment_intent_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
			invoice_id, account_id, customer_id,
			payment_rail, provider_name, status,
			amount_minor_units, currency_code, settled_amount_minor_units, settled_currency_code,
			fx_rate_id, fx_rate_source, fx_rate_timestamp, fx_base_currency, fx_target_currency, fx_rate_value,
			payment_method_token, provider_payment_id, idempotency_key,
			immutable_after_status, evidence_id, ledger_entry_id,
			authorised_at, captured_at, settled_at, failed_at, failure_reason,
			correlation_id, causation_id, trace_id, version, created_at, updated_at,
			simulated
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, COALESCE(NULLIF($3, '')::uuid, '` + zeroUUID + `'::uuid), $4, NULLIF($5, ''),
			NULLIF($6, '')::uuid, $7::uuid, $8::uuid,
			$9, $10, $11,
			$12, $13, $14, NULLIF($15, ''),
			NULLIF($16, ''), NULLIF($17, ''), $18, NULLIF($19, ''), NULLIF($20, ''), NULLIF($21, '')::numeric,
			NULLIF($22, ''), NULLIF($23, ''), $24,
			$25, NULLIF($26, ''), NULLIF($27, ''),
			$28, $29, $30, $31, NULLIF($32, ''),
			NULLIF($33, ''), NULLIF($34, ''), NULLIF($35, ''), $36, $37, $38,
			$39
		)
		RETURNING payment_intent_id, created_at, updated_at
	`

	var settledMinor any
	if pi.SettledAmountMinorUnits > 0 {
		settledMinor = pi.SettledAmountMinorUnits
	}

	err := db.QueryRow(ctx, query,
		pi.ID, pi.TenantID, pi.BrandID, pi.DataResidencyRegion, pi.JurisdictionCode,
		pi.InvoiceID, pi.AccountID, pi.CustomerID,
		pi.PaymentRail, pi.ProviderName, pi.Status,
		pi.AmountMinorUnits, pi.CurrencyCode, settledMinor, pi.SettledCurrencyCode,
		fxRateID, fxSource, nullableTime(fxTS), fxBase, fxTarget, fxValue,
		pi.PaymentMethodToken, pi.ProviderPaymentID, pi.IdempotencyKey,
		pi.ImmutableAfterStatus, pi.EvidenceID, pi.LedgerEntryID,
		nullableTime(pi.AuthorisedAt), nullableTime(pi.CapturedAt), nullableTime(pi.SettledAt), nullableTime(pi.FailedAt), pi.FailureReason,
		pi.CorrelationID, pi.CausationID, pi.TraceID, pi.Version, pi.CreatedAt, pi.UpdatedAt,
		pi.Simulated,
	).Scan(&pi.ID, &pi.CreatedAt, &pi.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to create payment intent: %w", err)
	}
	return nil
}

// Update persists a state transition with optimistic locking on version. The
// caller increments pi.Version via the aggregate before calling; we match on
// version-1 and write version.
func (r *paymentRepository) Update(ctx context.Context, pi *payment.PaymentIntent) error {
	db := GetQueryer(ctx, r.pool)

	var settledMinor any
	if pi.SettledAmountMinorUnits > 0 {
		settledMinor = pi.SettledAmountMinorUnits
	}
	fxRateID, fxSource, fxBase, fxTarget, fxValue := "", "", "", "", ""
	var fxTS *time.Time
	if pi.FX != nil {
		fxRateID, fxSource = pi.FX.RateID, pi.FX.RateSource
		fxBase, fxTarget, fxValue = pi.FX.BaseCurrency, pi.FX.TargetCurrency, pi.FX.RateValue
		if !pi.FX.RateTimestamp.IsZero() {
			fxTS = &pi.FX.RateTimestamp
		}
	}

	query := `
		UPDATE payments.payment_intents SET
			status = $1,
			settled_amount_minor_units = $2,
			settled_currency_code = NULLIF($3, ''),
			fx_rate_id = NULLIF($4, ''), fx_rate_source = NULLIF($5, ''), fx_rate_timestamp = $6,
			fx_base_currency = NULLIF($7, ''), fx_target_currency = NULLIF($8, ''), fx_rate_value = NULLIF($9, '')::numeric,
			provider_payment_id = NULLIF($10, ''),
			evidence_id = NULLIF($11, ''), ledger_entry_id = NULLIF($12, ''),
			authorised_at = $13, captured_at = $14, settled_at = $15, failed_at = $16,
			failure_reason = NULLIF($17, ''),
			version = $18, updated_at = NOW(),
			simulated = $22
		WHERE payment_intent_id = $19::uuid AND tenant_id = $20::uuid AND version = $21
	`

	tag, err := db.Exec(ctx, query,
		pi.Status,
		settledMinor, pi.SettledCurrencyCode,
		fxRateID, fxSource, nullableTime(fxTS), fxBase, fxTarget, fxValue,
		pi.ProviderPaymentID,
		pi.EvidenceID, pi.LedgerEntryID,
		nullableTime(pi.AuthorisedAt), nullableTime(pi.CapturedAt), nullableTime(pi.SettledAt), nullableTime(pi.FailedAt),
		pi.FailureReason,
		pi.Version, pi.ID, pi.TenantID, pi.Version-1,
		pi.Simulated,
	)
	if err != nil {
		return fmt.Errorf("failed to update payment intent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}
	return nil
}

func (r *paymentRepository) GetByID(ctx context.Context, tenantID, id string) (*payment.PaymentIntent, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectIntentColumns + ` WHERE payment_intent_id = $1::uuid AND tenant_id = $2::uuid`
	pi, err := scanIntent(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return pi, nil
}

func (r *paymentRepository) GetByIDForUpdate(ctx context.Context, tenantID, id string) (*payment.PaymentIntent, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectIntentColumns + ` WHERE payment_intent_id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`
	pi, err := scanIntent(db.QueryRow(ctx, query, id, tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return pi, nil
}

func (r *paymentRepository) FindByIdempotencyKey(ctx context.Context, tenantID, idempotencyKey string) (*payment.PaymentIntent, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectIntentColumns + ` WHERE tenant_id = $1::uuid AND idempotency_key = $2`
	pi, err := scanIntent(db.QueryRow(ctx, query, tenantID, idempotencyKey))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return pi, nil
}

func (r *paymentRepository) FindByProviderPaymentID(ctx context.Context, tenantID, providerName, providerPaymentID string) (*payment.PaymentIntent, error) {
	db := GetQueryer(ctx, r.pool)
	query := selectIntentColumns + ` WHERE tenant_id = $1::uuid AND provider_name = $2 AND provider_payment_id = $3`
	pi, err := scanIntent(db.QueryRow(ctx, query, tenantID, providerName, providerPaymentID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return pi, nil
}

func (r *paymentRepository) ListByAccount(ctx context.Context, tenantID, accountID, status string, limit int, cursor string) ([]payment.PaymentIntent, string, error) {
	db := GetQueryer(ctx, r.pool)
	limit = clampLimit(limit)

	query := selectIntentColumns + ` WHERE tenant_id = $1::uuid AND account_id = $2::uuid`
	args := []any{tenantID, accountID}
	idx := 3
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", idx)
		args = append(args, status)
		idx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND payment_intent_id > $%d::uuid", idx)
		args = append(args, cursor)
		idx++
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", idx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	return paginateIntents(rows, limit)
}

func (r *paymentRepository) ListByTenant(ctx context.Context, tenantID, status string, limit int, cursor string) ([]payment.PaymentIntent, string, error) {
	db := GetQueryer(ctx, r.pool)
	limit = clampLimit(limit)

	query := selectIntentColumns + ` WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	idx := 2
	if status != "" {
		query += fmt.Sprintf(" AND status = $%d", idx)
		args = append(args, status)
		idx++
	}
	if cursor != "" {
		query += fmt.Sprintf(" AND payment_intent_id > $%d::uuid", idx)
		args = append(args, cursor)
		idx++
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", idx)
	args = append(args, limit+1)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	return paginateIntents(rows, limit)
}

func (r *paymentRepository) CountByStatus(ctx context.Context, tenantID string) (map[string]int, error) {
	db := GetQueryer(ctx, r.pool)
	rows, err := db.Query(ctx, `SELECT status, COUNT(*) FROM payments.payment_intents WHERE tenant_id = $1::uuid AND NOT simulated GROUP BY status`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		counts[s] = n
	}
	return counts, rows.Err()
}

func (r *paymentRepository) CountSimulated(ctx context.Context, tenantID string) (int, error) {
	var n int
	err := GetQueryer(ctx, r.pool).QueryRow(ctx,
		`SELECT COUNT(*) FROM payments.payment_intents WHERE tenant_id = $1::uuid AND simulated`, tenantID).Scan(&n)
	return n, err
}

// ─── payment_events (append-only log) ─────────────────────────────────────────

func (r *paymentRepository) AppendEvent(ctx context.Context, ev *payment.PaymentEvent) error {
	db := GetQueryer(ctx, r.pool)
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	if ev.DataResidencyRegion == "" {
		ev.DataResidencyRegion = "us-east-1"
	}

	providerData := "null"
	if len(ev.ProviderEventData) > 0 {
		b, err := marshalJSON(ev.ProviderEventData)
		if err != nil {
			return fmt.Errorf("marshal provider_event_data: %w", err)
		}
		providerData = b
	}

	var eventAmount any
	if ev.EventAmountMinor != 0 {
		eventAmount = ev.EventAmountMinor
	}

	query := `
		INSERT INTO payments.payment_events (
			event_id, payment_intent_id, tenant_id, data_residency_region,
			event_type, from_status, to_status, provider_event_id, provider_event_data,
			event_amount_minor_units, currency_code, evidence_id, correlation_id, occurred_at
		)
		VALUES (
			COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()),
			$2::uuid, $3::uuid, $4,
			$5, NULLIF($6, ''), NULLIF($7, ''), NULLIF($8, ''), $9::jsonb,
			$10, NULLIF($11, ''), NULLIF($12, ''), NULLIF($13, ''), $14
		)
		RETURNING event_id
	`
	err := db.QueryRow(ctx, query,
		ev.EventID, ev.PaymentIntentID, ev.TenantID, ev.DataResidencyRegion,
		ev.EventType, ev.FromStatus, ev.ToStatus, ev.ProviderEventID, providerData,
		eventAmount, ev.CurrencyCode, ev.EvidenceID, ev.CorrelationID, ev.OccurredAt,
	).Scan(&ev.EventID)
	if err != nil {
		return fmt.Errorf("failed to append payment event: %w", err)
	}
	return nil
}

func (r *paymentRepository) ListEvents(ctx context.Context, tenantID, paymentIntentID string) ([]payment.PaymentEvent, error) {
	db := GetQueryer(ctx, r.pool)
	query := `
		SELECT event_id, payment_intent_id, tenant_id, data_residency_region,
		       event_type, from_status, to_status, provider_event_id, provider_event_data,
		       event_amount_minor_units, currency_code, evidence_id, correlation_id, occurred_at
		FROM payments.payment_events
		WHERE tenant_id = $1::uuid AND payment_intent_id = $2::uuid
		ORDER BY occurred_at DESC`
	rows, err := db.Query(ctx, query, tenantID, paymentIntentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []payment.PaymentEvent
	for rows.Next() {
		var ev payment.PaymentEvent
		var providerData []byte
		var fromStatus, toStatus, providerEventID, currency, evidenceID, correlationID *string
		var eventAmount *int64
		if err := rows.Scan(
			&ev.EventID, &ev.PaymentIntentID, &ev.TenantID, &ev.DataResidencyRegion,
			&ev.EventType, &fromStatus, &toStatus, &providerEventID, &providerData,
			&eventAmount, &currency, &evidenceID, &correlationID, &ev.OccurredAt,
		); err != nil {
			return nil, err
		}
		ev.FromStatus = derefString(fromStatus)
		ev.ToStatus = derefString(toStatus)
		ev.ProviderEventID = derefString(providerEventID)
		ev.CurrencyCode = derefString(currency)
		ev.EvidenceID = derefString(evidenceID)
		ev.CorrelationID = derefString(correlationID)
		if eventAmount != nil {
			ev.EventAmountMinor = *eventAmount
		}
		if len(providerData) > 0 {
			_ = unmarshalJSON(providerData, &ev.ProviderEventData)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (r *paymentRepository) ProviderEventSeen(ctx context.Context, tenantID, providerEventID string) (bool, error) {
	if providerEventID == "" {
		return false, nil
	}
	db := GetQueryer(ctx, r.pool)
	var exists bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM payments.payment_events
		 WHERE tenant_id = $1::uuid AND provider_event_id = $2)`,
		tenantID, providerEventID).Scan(&exists)
	return exists, err
}

// ─── scan helpers ─────────────────────────────────────────────────────────────

const selectIntentColumns = `
	SELECT payment_intent_id, tenant_id, brand_id, data_residency_region, jurisdiction_code,
	       invoice_id, account_id, customer_id,
	       payment_rail, provider_name, status,
	       amount_minor_units, currency_code, settled_amount_minor_units, settled_currency_code,
	       fx_rate_id, fx_rate_source, fx_rate_timestamp, fx_base_currency, fx_target_currency, fx_rate_value,
	       payment_method_token, provider_payment_id, idempotency_key,
	       immutable_after_status, evidence_id, ledger_entry_id,
	       authorised_at, captured_at, settled_at, failed_at, failure_reason,
	       correlation_id, causation_id, trace_id, version, created_at, updated_at,
	       simulated
	FROM payments.payment_intents`

func paginateIntents(rows pgx.Rows, limit int) ([]payment.PaymentIntent, string, error) {
	intents, err := scanIntents(rows)
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(intents) > limit {
		next = intents[limit-1].ID
		intents = intents[:limit]
	}
	return intents, next, nil
}

func scanIntents(rows pgx.Rows) ([]payment.PaymentIntent, error) {
	var out []payment.PaymentIntent
	for rows.Next() {
		pi, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *pi)
	}
	return out, rows.Err()
}

func scanIntent(row rowScanner) (*payment.PaymentIntent, error) {
	var pi payment.PaymentIntent
	var (
		jurisdiction, invoiceID, settledCurrency                   *string
		fxRateID, fxSource, fxBase, fxTarget, fxValue              *string
		paymentToken, providerPaymentID, evidenceID, ledgerEntryID *string
		failureReason, correlationID, causationID, traceID         *string
		settledMinor                                               *int64
		fxTS, authorisedAt, capturedAt, settledAt, failedAt        *time.Time
	)

	err := row.Scan(
		&pi.ID, &pi.TenantID, &pi.BrandID, &pi.DataResidencyRegion, &jurisdiction,
		&invoiceID, &pi.AccountID, &pi.CustomerID,
		&pi.PaymentRail, &pi.ProviderName, &pi.Status,
		&pi.AmountMinorUnits, &pi.CurrencyCode, &settledMinor, &settledCurrency,
		&fxRateID, &fxSource, &fxTS, &fxBase, &fxTarget, &fxValue,
		&paymentToken, &providerPaymentID, &pi.IdempotencyKey,
		&pi.ImmutableAfterStatus, &evidenceID, &ledgerEntryID,
		&authorisedAt, &capturedAt, &settledAt, &failedAt, &failureReason,
		&correlationID, &causationID, &traceID, &pi.Version, &pi.CreatedAt, &pi.UpdatedAt,
		&pi.Simulated,
	)
	if err != nil {
		return nil, err
	}

	pi.JurisdictionCode = derefString(jurisdiction)
	pi.InvoiceID = derefString(invoiceID)
	pi.SettledCurrencyCode = derefString(settledCurrency)
	pi.PaymentMethodToken = derefString(paymentToken)
	pi.ProviderPaymentID = derefString(providerPaymentID)
	pi.EvidenceID = derefString(evidenceID)
	pi.LedgerEntryID = derefString(ledgerEntryID)
	pi.FailureReason = derefString(failureReason)
	pi.CorrelationID = derefString(correlationID)
	pi.CausationID = derefString(causationID)
	pi.TraceID = derefString(traceID)
	if settledMinor != nil {
		pi.SettledAmountMinorUnits = *settledMinor
	}
	pi.AuthorisedAt = authorisedAt
	pi.CapturedAt = capturedAt
	pi.SettledAt = settledAt
	pi.FailedAt = failedAt

	if fxRateID != nil || fxSource != nil || fxValue != nil || fxTS != nil {
		fx := &payment.FXSnapshot{
			RateID:         derefString(fxRateID),
			RateSource:     derefString(fxSource),
			BaseCurrency:   derefString(fxBase),
			TargetCurrency: derefString(fxTarget),
			RateValue:      derefString(fxValue),
		}
		if fxTS != nil {
			fx.RateTimestamp = *fxTS
		}
		pi.FX = fx
	}
	return &pi, nil
}

func clampLimit(limit int) int {
	if limit <= 0 || limit > 100 {
		return 50
	}
	return limit
}
