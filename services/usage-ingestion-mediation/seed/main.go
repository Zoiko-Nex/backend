// seed inserts representative development fixtures into the usage schema.
// Usage:
//
//	DATABASE_URL=postgres://... go run ./seed
//	POSTGRES_DSN=postgres://...  go run ./seed
//
// All UUIDs are deterministic so re-runs are idempotent (ON CONFLICT DO NOTHING).
package main

import (
	"context"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

const (
	tenantID = "10000000-0000-0000-0000-000000000001"
	brandID  = "20000000-0000-0000-0000-000000000001"

	rawID1 = "a1000000-0000-0000-0000-000000000001"
	rawID2 = "a1000000-0000-0000-0000-000000000002"
	rawID3 = "a1000000-0000-0000-0000-000000000003"
	rawID4 = "a1000000-0000-0000-0000-000000000004"

	normID1 = "b2000000-0000-0000-0000-000000000001"
	normID2 = "b2000000-0000-0000-0000-000000000002"

	ratedID1 = "c3000000-0000-0000-0000-000000000001"

	suspID1 = "d4000000-0000-0000-0000-000000000001"
	suspID2 = "d4000000-0000-0000-0000-000000000002"

	subscriberID = "e5000000-0000-0000-0000-000000000001"
	accountID    = "f6000000-0000-0000-0000-000000000001"
	customerID   = "a7000000-0000-0000-0000-000000000001"
)

func main() {
	_ = godotenv.Load()

	if err := configguard.RequireDevEnvironment(os.Getenv("APP_ENV")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		logger.Error("POSTGRES_DSN or DATABASE_URL is required")
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		logger.Error("connect failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		logger.Error("ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("connected to postgres")

	steps := []struct {
		name string
		fn   func(context.Context, *pgxpool.Pool) error
	}{
		{"raw_records", seedRawRecords},
		{"normalised_records", seedNormalisedRecords},
		{"rated_records", seedRatedRecords},
		{"suspense_queue", seedSuspenseQueue},
	}

	for _, s := range steps {
		if err := s.fn(ctx, pool); err != nil {
			logger.Error("seed step failed", slog.String("step", s.name), slog.String("error", err.Error()))
			os.Exit(1)
		}
		logger.Info("seeded", slog.String("table", s.name))
	}
	logger.Info("seed complete")
}

func seedRawRecords(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()
	records := []struct {
		id, sourceType, sourceSys string
		payload                   string
		status                    string
		usageStart                time.Time
	}{
		{rawID1, "CDR_DATA", "CORE-MNO-01", `{"bytes":1048576,"apn":"internet","rat":"LTE"}`, "NORMALISED", now.Add(-2 * time.Hour)},
		{rawID2, "CDR_VOICE", "CORE-MNO-01", `{"duration_secs":120,"cli":"447911000001","called":"447922000002","direction":"MO"}`, "NORMALISED", now.Add(-90 * time.Minute)},
		{rawID3, "CDR_SMS", "CORE-MNO-01", `{"message_count":1,"destination":"447900000001","encoding":"GSM7"}`, "SUSPENDED", now.Add(-1 * time.Hour)},
		{rawID4, "CDR_DATA", "CORE-MNO-02", `{"bytes":204800,"apn":"mms","rat":"NR"}`, "RECEIVED", now.Add(-30 * time.Minute)},
	}

	for _, r := range records {
		_, err := pool.Exec(ctx, `
			INSERT INTO usage.raw_records (
				raw_record_id, tenant_id, brand_id,
				source_type, source_system, external_record_id,
				msisdn, subscriber_id, account_id, customer_id,
				usage_start_at, raw_payload, raw_payload_format, status
			) VALUES (
				$1::uuid, $2::uuid, $3::uuid,
				$4, $5, $6,
				'447900000099', $7::uuid, $8::uuid, $9::uuid,
				$10, $11::jsonb, 'JSON', $12
			)
			ON CONFLICT (raw_record_id) DO NOTHING`,
			r.id, tenantID, brandID,
			r.sourceType, r.sourceSys, fmt.Sprintf("EXT-%s", r.id[:8]),
			subscriberID, accountID, customerID,
			r.usageStart, r.payload, r.status,
		)
		if err != nil {
			return fmt.Errorf("insert raw_record %s: %w", r.id, err)
		}
	}
	return nil
}

func seedNormalisedRecords(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()
	records := []struct {
		id, rawID, usageType string
		qty                  float64
		qtyUnit              string
		status               string
		usageStart           time.Time
	}{
		{normID1, rawID1, "DATA", 1048576, "BYTES", "RATED", now.Add(-2 * time.Hour)},
		{normID2, rawID2, "VOICE_MO", 120, "SECONDS", "PENDING_RATING", now.Add(-90 * time.Minute)},
	}

	for _, r := range records {
		_, err := pool.Exec(ctx, `
			INSERT INTO usage.normalised_records (
				normalised_id, raw_record_id, tenant_id, brand_id,
				subscriber_id, account_id, customer_id,
				usage_type, quantity, quantity_unit,
				usage_start_at, status
			) VALUES (
				$1::uuid, $2::uuid, $3::uuid, $4::uuid,
				$5::uuid, $6::uuid, $7::uuid,
				$8, $9, $10,
				$11, $12
			)
			ON CONFLICT (normalised_id) DO NOTHING`,
			r.id, r.rawID, tenantID, brandID,
			subscriberID, accountID, customerID,
			r.usageType, r.qty, r.qtyUnit,
			r.usageStart, r.status,
		)
		if err != nil {
			return fmt.Errorf("insert normalised_record %s: %w", r.id, err)
		}
	}
	return nil
}

func seedRatedRecords(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO usage.rated_records (
			rated_id, normalised_id, raw_record_id,
			tenant_id, brand_id,
			is_billable, usage_type,
			rate_per_unit, quantity_rated,
			charge_amount_minor_units, currency_code,
			tax_rate_bps, tax_amount_minor_units,
			partner_cost_minor_units, partner_currency_code,
			rated_by
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid,
			$4::uuid, $5::uuid,
			true, 'DATA',
			1, 1048576,
			105, 'GBP',
			200, 2,
			80, 'GBP',
			'SEED'
		)
		ON CONFLICT (rated_id) DO NOTHING`,
		ratedID1, normID1, rawID1, tenantID, brandID,
	)
	if err != nil {
		return fmt.Errorf("insert rated_record: %w", err)
	}
	return nil
}

func seedSuspenseQueue(ctx context.Context, pool *pgxpool.Pool) error {
	records := []struct {
		id, rawID, reason, code, status string
	}{
		{suspID1, rawID3, "unknown subscriber identifier — MSISDN not found in subscriber registry", "SUBSCRIBER_NOT_FOUND", "OPEN"},
		{suspID2, rawID4, "duplicate external_record_id within deduplication window", "DUPLICATE_RECORD", "UNDER_REVIEW"},
	}

	for _, r := range records {
		_, err := pool.Exec(ctx, `
			INSERT INTO usage.suspense_queue (
				suspense_id, raw_record_id, tenant_id,
				failure_reason, failure_code, status
			) VALUES (
				$1::uuid, $2::uuid, $3::uuid,
				$4, $5, $6
			)
			ON CONFLICT (suspense_id) DO NOTHING`,
			r.id, r.rawID, tenantID,
			r.reason, r.code, r.status,
		)
		if err != nil {
			return fmt.Errorf("insert suspense_queue %s: %w", r.id, err)
		}
	}
	return nil
}
