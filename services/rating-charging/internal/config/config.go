package config

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

type Config struct {
	GRPCAddr                string
	HTTPAddr                string
	AllowedOrigins          []string
	PostgresDSN             string
	GracefulShutdownTimeout time.Duration
	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
	IdentityJWKSURL         string
	CatalogueURL            string
	CustomerAccountURL      string
}

func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50057"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8085"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN:             os.Getenv("POSTGRES_DSN"),
		GracefulShutdownTimeout: 15 * time.Second,
		KafkaBrokers:            strings.Split(envOrDefault("KAFKA_BROKERS", ""), ","),
		OutboxPollInterval:      durationOrDefault("OUTBOX_POLL_INTERVAL", 5*time.Second),
		OutboxBatchSize:         intOrDefault("OUTBOX_BATCH_SIZE", 100),
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		// In-network defaults, as order-management and billing use.
		CatalogueURL:       envOrDefault("CATALOGUE_URL", "http://product-catalogue-commercial:8082"),
		CustomerAccountURL: envOrDefault("CUSTOMER_ACCOUNT_URL", "http://customer-account:8081"),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func durationOrDefault(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func intOrDefault(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
