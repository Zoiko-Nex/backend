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
	IdentityJWKSURL         string
	GracefulShutdownTimeout time.Duration
	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
}

func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50055"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8084"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		GracefulShutdownTimeout: 15 * time.Second,
		KafkaBrokers:            strings.Split(envOrDefault("KAFKA_BROKERS", ""), ","),
		OutboxPollInterval:      envDurationOrDefault("OUTBOX_POLL_INTERVAL", 5*time.Second),
		OutboxBatchSize:         envIntOrDefault("OUTBOX_BATCH_SIZE", 100),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envIntOrDefault(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envDurationOrDefault(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
