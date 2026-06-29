package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

type Config struct {
	GRPCAddr        string
	HTTPAddr        string
	AllowedOrigins  []string
	PostgresDSN     string
	IdentityJWKSURL string
	RedisAddr       string
	RedisPassword   string
	RedisDB         int

	KafkaBrokers []string

	EvidenceLedgerURL     string
	JurisdictionPolicyURL string

	OutboxPollInterval time.Duration
	OutboxBatchSize    int

	IdempotencyStoreType string
	IdempotencyTTL       time.Duration

	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50063"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8086"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=require"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		RedisAddr:               envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                 0,
		KafkaBrokers:            strings.Split(envOrDefault("KAFKA_BROKERS", "localhost:9092"), ","),
		EvidenceLedgerURL:       envOrDefault("EVIDENCE_LEDGER_URL", "http://evidence-ledger:8080"),
		JurisdictionPolicyURL:   envOrDefault("JURISDICTION_POLICY_URL", "http://jurisdiction-policy:8090"),
		OutboxPollInterval:      5 * time.Second,
		OutboxBatchSize:         100,
		IdempotencyStoreType:    envOrDefault("IDEMPOTENCY_STORE_TYPE", "postgres"),
		IdempotencyTTL:          24 * time.Hour,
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
	if strings.TrimSpace(c.PostgresDSN) == "" {
		return fmt.Errorf("POSTGRES_DSN is required (no insecure default; use sslmode=require or verify-full)")
	}
	if os.Getenv("ALLOW_INSECURE_DB") != "true" && strings.Contains(c.PostgresDSN, "sslmode=disable") {
		return fmt.Errorf("POSTGRES_DSN uses sslmode=disable (plaintext); set sslmode=require, or ALLOW_INSECURE_DB=true for local dev only")
	}
	return nil
}
