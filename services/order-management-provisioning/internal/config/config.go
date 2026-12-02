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
	CustomerAccountURL      string
	TemporalHostPort        string
	TemporalTaskQueue       string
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
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50054"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8083"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:    envOrDefault("IDENTITY_JWKS_URL", ""),
		CustomerAccountURL: envOrDefault("CUSTOMER_ACCOUNT_URL", "http://customer-account:8081"),
		// Temporal connection. Optional in dev: if unreachable the service still
		// serves HTTP/gRPC and only the saga worker is disabled.
		TemporalHostPort:        envOrDefault("TEMPORAL_HOSTPORT", "temporal:7233"),
		TemporalTaskQueue:       envOrDefault("TEMPORAL_TASK_QUEUE", "ORDER_TASK_QUEUE"),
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
