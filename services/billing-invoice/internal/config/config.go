package config

import (
	"os"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

type Config struct {
	GRPCAddr                string
	HTTPAddr                string
	AllowedOrigins          []string
	PostgresDSN             string
	IdentityJWKSURL         string
	TaxJurisdictionGRPCAddr string
	CustomerAccountURL      string
	TaxJurisdictionURL      string
	CatalogueURL            string
	// The service account the monthly bill run asks tax-jurisdiction with, and
	// the evidence ledger. Without them monthly billing stays off.
	IdentityTokenURL        string
	BillingClientID         string
	BillingClientSecret     string
	EvidenceLedgerGRPCAddr  string
	// PaymentsURL is where approved refunds are sent. Empty: they wait.
	PaymentsURL             string
	// DunningURL is asked for an open dispute before every refund.
	DunningURL              string
	// FinanceLedgerURL is asked for a closed month before every write-off.
	FinanceLedgerURL        string
	// AllowFallbackTax permits the NoOp tax client, which invents a flat 10%.
	// Dev/CI only — there is no insecure default.
	AllowFallbackTax        bool
	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50058"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8092"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: POSTGRES_DSN must be supplied explicitly so a
		// missing value fails fast at boot (Validate) instead of silently
		// connecting to a hardcoded fallback. See CLAUDE.md §15.
		PostgresDSN:             os.Getenv("POSTGRES_DSN"),
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		TaxJurisdictionGRPCAddr: envOrDefault("TAX_JURISDICTION_GRPC_ADDR", "localhost:50065"),
		TaxJurisdictionURL:      envOrDefault("TAX_JURISDICTION_URL", "http://localhost:8089"),
		// Same in-network default as order-management uses for customer-account.
		CustomerAccountURL:      envOrDefault("CUSTOMER_ACCOUNT_URL", "http://customer-account:8081"),
		CatalogueURL:            envOrDefault("CATALOGUE_URL", "http://product-catalogue-commercial:8082"),
		IdentityTokenURL:        os.Getenv("IDENTITY_TOKEN_URL"),
		BillingClientID:         os.Getenv("BILLING_CLIENT_ID"),
		BillingClientSecret:     os.Getenv("BILLING_CLIENT_SECRET"),
		EvidenceLedgerGRPCAddr:  os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
		PaymentsURL:             os.Getenv("PAYMENTS_URL"),
		DunningURL:              envOrDefault("DUNNING_URL", "http://dunning-collections-disputes:8095"),
		FinanceLedgerURL:        envOrDefault("FINANCE_LEDGER_URL", "http://finance-fabric-ledger:8084"),
		AllowFallbackTax:        os.Getenv("BILLING_ALLOW_FALLBACK_TAX") == "true",
		KafkaBrokers:            brokers,
		OutboxPollInterval:      5 * time.Second,
		OutboxBatchSize:         100,
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
