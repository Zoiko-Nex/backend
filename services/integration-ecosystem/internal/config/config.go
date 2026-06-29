package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds all runtime configuration for the integration-ecosystem service.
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
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50067"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8097"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=require"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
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
	if strings.TrimSpace(c.PostgresDSN) == "" {
		return fmt.Errorf("POSTGRES_DSN is required (no insecure default; use sslmode=require or verify-full)")
	}
	if os.Getenv("ALLOW_INSECURE_DB") != "true" && strings.Contains(c.PostgresDSN, "sslmode=disable") {
		return fmt.Errorf("POSTGRES_DSN uses sslmode=disable (plaintext); set sslmode=require, or ALLOW_INSECURE_DB=true for local dev only")
	}
	return nil
}
