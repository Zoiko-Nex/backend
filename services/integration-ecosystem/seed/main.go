// Integration-Ecosystem seed — inserts deterministic dev fixtures.
// Run: go run ./seed
// Env: POSTGRES_DSN or DATABASE_URL (same as main service)
package main

import (
	"context"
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

	// Deterministic tenant / brand for dev fixtures
	const (
		tenantID = "10000000-0000-0000-0000-000000000001"
		brandID  = "20000000-0000-0000-0000-000000000001"
		region   = "EMEA"
	)

	// ─── Connectors ──────────────────────────────────────────────────────────
	connectors := []struct {
		id            string
		name          string
		connType      string
		provider      string
		authType      string
		vaultPath     string
		status        string
	}{
		{
			id:        "c0000000-0000-0000-0000-000000000001",
			name:      "Stripe Payment Gateway",
			connType:  "PAYMENT_GATEWAY",
			provider:  "stripe.com",
			authType:  "API_KEY",
			vaultPath: "secret/integration/stripe/api-key",
			status:    "ACTIVE",
		},
		{
			id:        "c0000000-0000-0000-0000-000000000002",
			name:      "M-Pesa Mobile Money",
			connType:  "MOBILE_MONEY",
			provider:  "safaricom.co.ke",
			authType:  "OAUTH2_CLIENT_CREDENTIALS",
			vaultPath: "secret/integration/mpesa/oauth",
			status:    "ACTIVE",
		},
		{
			id:        "c0000000-0000-0000-0000-000000000003",
			name:      "Onfido KYC",
			connType:  "KYC_VENDOR",
			provider:  "onfido.com",
			authType:  "API_KEY",
			vaultPath: "secret/integration/onfido/api-key",
			status:    "DRAFT",
		},
		{
			id:        "c0000000-0000-0000-0000-000000000004",
			name:      "Partner ILD Carrier (Tier-1)",
			connType:  "ILD_CARRIER",
			provider:  "partner-ild.example.com",
			authType:  "MTLS",
			vaultPath: "secret/integration/ild-carrier/mtls-cert",
			status:    "SUSPENDED",
		},
	}

	for _, c := range connectors {
		_, err := pool.Exec(ctx, `
			INSERT INTO integration.connectors
				(id, tenant_id, brand_id, region, name, connector_type, provider,
				 auth_type, vault_credential_path, status, version, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,1,NOW(),NOW())
			ON CONFLICT (id) DO NOTHING`,
			c.id, tenantID, brandID, region, c.name, c.connType,
			c.provider, c.authType, c.vaultPath, c.status,
		)
		if err != nil {
			logger.Error("connector insert failed",
				slog.String("id", c.id),
				slog.String("error", err.Error()),
			)
			os.Exit(1)
		}
		logger.Info("connector seeded", slog.String("id", c.id), slog.String("name", c.name))
	}

	// ─── DLQ Records ─────────────────────────────────────────────────────────
	dlqRecords := []struct {
		id          string
		connectorID string
		eventType   string
		payload     string
		reason      string
		status      string
	}{
		{
			id:          "d0000000-0000-0000-0000-000000000001",
			connectorID: "c0000000-0000-0000-0000-000000000001",
			eventType:   "PaymentWebhookReceived",
			payload:     `{"payment_id":"pay_test_001","amount":5000,"currency":"USD","status":"failed"}`,
			reason:      "downstream timeout after 3 retries",
			status:      "PENDING",
		},
		{
			id:          "d0000000-0000-0000-0000-000000000002",
			connectorID: "c0000000-0000-0000-0000-000000000002",
			eventType:   "MobileMoneyCallbackReceived",
			payload:     `{"transaction_id":"mpesa_txn_002","amount":1500,"currency":"KES","result_code":"0"}`,
			reason:      "idempotency key collision on initial delivery",
			status:      "PENDING",
		},
		{
			id:          "d0000000-0000-0000-0000-000000000003",
			connectorID: "c0000000-0000-0000-0000-000000000001",
			eventType:   "RefundWebhookReceived",
			payload:     `{"refund_id":"re_test_003","amount":1000,"currency":"USD"}`,
			reason:      "signature validation failed — rotated webhook secret",
			status:      "WRITTEN_OFF",
		},
	}

	for _, d := range dlqRecords {
		_, err := pool.Exec(ctx, `
			INSERT INTO integration.dlq_records
				(id, connector_id, tenant_id, region, event_type, payload, failure_reason,
				 status, attempt_count, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1,NOW(),NOW())
			ON CONFLICT (id) DO NOTHING`,
			d.id, d.connectorID, tenantID, region,
			d.eventType, d.payload, d.reason, d.status,
		)
		if err != nil {
			logger.Error("dlq insert failed",
				slog.String("id", d.id),
				slog.String("error", err.Error()),
			)
			os.Exit(1)
		}
		logger.Info("dlq record seeded", slog.String("id", d.id), slog.String("event_type", d.eventType))
	}

	fmt.Println("integration-ecosystem seed complete")
}
