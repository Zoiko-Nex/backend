package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration for the payments service.
type Config struct {
	GRPCAddr        string
	HTTPAddr        string
	AllowedOrigins  []string
	PostgresDSN     string
	IdentityJWKSURL string
	RedisAddr       string
	RedisPassword   string
	RedisDB         int

	EvidenceLedgerGRPCAddr string

	// WebhookSigningSecret is the shared secret used to verify HMAC-SHA256
	// signatures on inbound provider webhooks (platform-interface-control §7).
	// Empty in dev → signature verification is skipped with a logged warning.
	WebhookSigningSecret string

	// Outbox relay (ZN-ADR-010 / P0-4): Kafka brokers and poller tuning.
	KafkaBrokers       []string
	OutboxPollInterval time.Duration
	OutboxBatchSize    int

	GracefulShutdownTimeout time.Duration
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	return Config{
		GRPCAddr:               envOrDefault("GRPC_ADDR", ":50066"),
		HTTPAddr:               envOrDefault("HTTP_ADDR", ":8096"),
		AllowedOrigins:         strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:            envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"),
		IdentityJWKSURL:        envOrDefault("IDENTITY_JWKS_URL", ""),
		RedisAddr:              envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:          envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                0,
		EvidenceLedgerGRPCAddr: envOrDefault("EVIDENCE_LEDGER_GRPC_ADDR", "localhost:50056"),
		WebhookSigningSecret:   envOrDefault("WEBHOOK_SIGNING_SECRET", ""),
		KafkaBrokers:           splitAndTrim(envOrDefault("KAFKA_BROKERS", "")),
		OutboxPollInterval:     durationOrDefault("OUTBOX_POLL_INTERVAL", 5*time.Second),
		OutboxBatchSize:        intOrDefault("OUTBOX_BATCH_SIZE", 100),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

// splitAndTrim comma-splits a value, trimming whitespace and dropping empties.
func splitAndTrim(v string) []string {
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func intOrDefault(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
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

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
