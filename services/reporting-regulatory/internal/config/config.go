package config

import (
	"os"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

type Config struct {
	GRPCAddr        string
	HTTPAddr        string
	AllowedOrigins  []string
	PostgresDSN     string
	IdentityJWKSURL string

	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
	GracefulShutdownTimeout time.Duration

	// Sources of the FCC SIM-change record (backend #196). All three are
	// needed; without them POST /v1/fcc/sim-change-metrics answers 503.
	CustomerAccountURL string
	IntegrationURL     string
	FraudRiskURL       string

	// The monthly figures email (issue #114) reads billing and ordering as this
	// service's own account. Nothing is sent while one of these is empty.
	BillingURL       string
	OrderURL         string
	IdentityTokenURL string
	ClientID         string
	ClientSecret     string
}

func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50068"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8098"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		KafkaBrokers:            brokers,
		OutboxPollInterval:      5 * time.Second,
		OutboxBatchSize:         100,
		GracefulShutdownTimeout: 15 * time.Second,
		CustomerAccountURL:      os.Getenv("CUSTOMER_ACCOUNT_URL"),
		IntegrationURL:          os.Getenv("INTEGRATION_URL"),
		FraudRiskURL:            os.Getenv("FRAUD_RISK_URL"),
		BillingURL:              os.Getenv("BILLING_URL"),
		OrderURL:                os.Getenv("ORDER_URL"),
		IdentityTokenURL:        os.Getenv("IDENTITY_TOKEN_URL"),
		ClientID:                os.Getenv("REPORTING_CLIENT_ID"),
		ClientSecret:            os.Getenv("REPORTING_CLIENT_SECRET"),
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
