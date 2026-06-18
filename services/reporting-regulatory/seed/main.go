// Reporting & Regulatory seed — inserts deterministic dev fixtures.
// Run: go run ./seed
// Env: POSTGRES_DSN or DATABASE_URL
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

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
		region   = "EMEA"
	)

	sourceIDs, _ := json.Marshal([]string{
		"inv-00000000-0000-0000-0000-000000000001",
		"inv-00000000-0000-0000-0000-000000000002",
	})

	exports := []struct {
		id               string
		jurisdiction     string
		exportType       string
		reportPeriod     string
		status           string
		storageRef       string
		signingKeyID     string
		evidenceID       string
		policyVersionID  string
	}{
		{
			id:           "e0000000-0000-0000-0000-000000000001",
			jurisdiction: "GBR",
			exportType:   "TELECOM_REG_REPORT",
			reportPeriod: "2026-Q1",
			status:       "ACKNOWLEDGED",
			storageRef:   "gs://zoikonex-reports/GBR/2026-Q1/telecom-reg.csv.gz",
			signingKeyID: "key/reporting/signing/v1",
			evidenceID:   "EV-001-GBR-Q1-2026",
			policyVersionID: "policy/reporting/v1.2",
		},
		{
			id:           "e0000000-0000-0000-0000-000000000002",
			jurisdiction: "NGA",
			exportType:   "TAX_FILING",
			reportPeriod: "2026-01",
			status:       "SUBMITTED",
			storageRef:   "gs://zoikonex-reports/NGA/2026-01/tax-filing.xml",
			signingKeyID: "key/reporting/signing/v1",
			evidenceID:   "EV-002-NGA-01-2026",
			policyVersionID: "policy/reporting/v1.2",
		},
		{
			id:           "e0000000-0000-0000-0000-000000000003",
			jurisdiction: "KEN",
			exportType:   "KYC_REGISTER",
			reportPeriod: "2026-Q1",
			status:       "READY",
			storageRef:   "gs://zoikonex-reports/KEN/2026-Q1/kyc-register.json.gz",
			signingKeyID: "key/reporting/signing/v1",
			evidenceID:   "EV-003-KEN-Q1-2026",
			policyVersionID: "policy/reporting/v1.1",
		},
		{
			id:           "e0000000-0000-0000-0000-000000000004",
			jurisdiction: "GBR",
			exportType:   "REVENUE_REPORT",
			reportPeriod: "2026-Q1",
			status:       "GENERATING",
		},
		{
			id:           "e0000000-0000-0000-0000-000000000005",
			jurisdiction: "ZAF",
			exportType:   "FRAUD_REPORT",
			reportPeriod: "2026-02",
			status:       "FAILED",
		},
	}

	for _, ex := range exports {
		var storageRef, signingKeyID, evidenceID, policyVersionID *string
		if ex.storageRef != "" {
			storageRef = &ex.storageRef
			signingKeyID = &ex.signingKeyID
			evidenceID = &ex.evidenceID
			policyVersionID = &ex.policyVersionID
		}

		_, err := pool.Exec(ctx, `
			INSERT INTO reporting.regulatory_exports (
				export_id, tenant_id, brand_id, data_residency_region,
				jurisdiction_code, export_type, report_period, status,
				storage_ref, signing_key_id, evidence_id, policy_version_id,
				source_ids, correlation_id, created_at, updated_at, version
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,NOW(),NOW(),1)
			ON CONFLICT (export_id) DO NOTHING`,
			ex.id, tenantID, brandID, region,
			ex.jurisdiction, ex.exportType, ex.reportPeriod, ex.status,
			storageRef, signingKeyID, evidenceID, policyVersionID,
			sourceIDs, "seed-correlation-"+ex.id,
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

	fmt.Println("reporting-regulatory seed complete")
}
