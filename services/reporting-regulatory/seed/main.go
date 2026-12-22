// Reporting & Regulatory seed — inserts deterministic dev fixtures.
//
// Covers:
//   - All 5 export lifecycle statuses (GENERATING, READY, SUBMITTED, ACKNOWLEDGED, FAILED)
//   - 5 export types across 4 jurisdictions
//   - No outbox rows: a seed must never publish events (backend #115)
//
// Run: go run ./seed
// Env: POSTGRES_DSN or DATABASE_URL
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	if err := configguard.RequireDevEnvironment(os.Getenv("APP_ENV")); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"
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

	const (
		tenantID = "10000000-0000-0000-0000-000000000001"
		brandID  = "20000000-0000-0000-0000-000000000001"
	)

	sourceIDs, _ := json.Marshal([]string{
		"inv-00000000-0000-0000-0000-000000000001",
		"inv-00000000-0000-0000-0000-000000000002",
		"pmt-00000000-0000-0000-0000-000000000001",
	})

	type exportFixture struct {
		id              string
		region          string
		jurisdiction    string
		exportType      string
		reportPeriod    string
		status          string
		storageRef      *string
		signingKeyID    *string
		evidenceID      *string
		policyVersionID *string
		submittedAt     *time.Time
	}

	strPtr := func(s string) *string { return &s }
	timePtr := func(t time.Time) *time.Time { return &t }

	submitted := time.Now().Add(-48 * time.Hour).UTC()

	exports := []exportFixture{
		{
			id:              "e0000000-0000-0000-0000-000000000001",
			region:          "eu-west-2",
			jurisdiction:    "GBR",
			exportType:      "TELECOM_REG_REPORT",
			reportPeriod:    "2026-Q1",
			status:          "ACKNOWLEDGED",
			storageRef:      strPtr("gs://zoikonex-reports/GBR/2026-Q1/telecom-reg.csv.gz"),
			signingKeyID:    strPtr("key/reporting/signing/v1"),
			evidenceID:      strPtr("EV-001-GBR-Q1-2026"),
			policyVersionID: strPtr("policy/reporting/v1.2"),
			submittedAt:     timePtr(submitted),
		},
		{
			id:              "e0000000-0000-0000-0000-000000000002",
			region:          "af-south-1",
			jurisdiction:    "NGA",
			exportType:      "TAX_FILING",
			reportPeriod:    "2026-01",
			status:          "SUBMITTED",
			storageRef:      strPtr("gs://zoikonex-reports/NGA/2026-01/tax-filing.xml"),
			signingKeyID:    strPtr("key/reporting/signing/v1"),
			evidenceID:      strPtr("EV-002-NGA-01-2026"),
			policyVersionID: strPtr("policy/reporting/v1.2"),
			submittedAt:     timePtr(submitted),
		},
		{
			id:              "e0000000-0000-0000-0000-000000000003",
			region:          "af-south-1",
			jurisdiction:    "KEN",
			exportType:      "KYC_REGISTER",
			reportPeriod:    "2026-Q1",
			status:          "READY",
			storageRef:      strPtr("gs://zoikonex-reports/KEN/2026-Q1/kyc-register.json.gz"),
			signingKeyID:    strPtr("key/reporting/signing/v1"),
			evidenceID:      strPtr("EV-003-KEN-Q1-2026"),
			policyVersionID: strPtr("policy/reporting/v1.1"),
		},
		{
			id:           "e0000000-0000-0000-0000-000000000004",
			region:       "eu-west-2",
			jurisdiction: "GBR",
			exportType:   "REVENUE_REPORT",
			reportPeriod: "2026-Q1",
			status:       "GENERATING",
		},
		{
			id:           "e0000000-0000-0000-0000-000000000005",
			region:       "af-south-1",
			jurisdiction: "ZAF",
			exportType:   "FRAUD_REPORT",
			reportPeriod: "2026-02",
			status:       "FAILED",
		},
	}

	for _, ex := range exports {
		_, err := pool.Exec(ctx, `
			INSERT INTO reporting.regulatory_exports (
				export_id, tenant_id, brand_id, data_residency_region,
				jurisdiction_code, export_type, report_period, status,
				storage_ref, signing_key_id, evidence_id, policy_version_id,
				source_ids, submitted_at, correlation_id,
				created_at, updated_at, version
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,NOW(),NOW(),1)
			ON CONFLICT (export_id) DO NOTHING`,
			ex.id, tenantID, brandID, ex.region,
			ex.jurisdiction, ex.exportType, ex.reportPeriod, ex.status,
			ex.storageRef, ex.signingKeyID, ex.evidenceID, ex.policyVersionID,
			sourceIDs, ex.submittedAt, "seed-corr-"+ex.id,
		)
		if err != nil {
			logger.Error("export insert failed", slog.String("id", ex.id), slog.String("error", err.Error()))
			os.Exit(1)
		}
		logger.Info("export seeded",
			slog.String("id", ex.id),
			slog.String("type", ex.exportType),
			slog.String("status", ex.status),
		)
	}

	fmt.Println("\nreporting-regulatory seed complete")
	fmt.Println("  exports:  5 (GENERATING, READY, SUBMITTED, ACKNOWLEDGED, FAILED)")
	fmt.Println("  regions:  eu-west-2, af-south-1")
	fmt.Println("  types:    TELECOM_REG_REPORT, TAX_FILING, KYC_REGISTER, REVENUE_REPORT, FRAUD_REPORT")
}
