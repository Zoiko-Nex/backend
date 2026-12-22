package config

import (
	"errors"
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

	// SimulatedGatewayRequested records that the removed
	// PAYMENTS_ALLOW_SIMULATED_GATEWAY option is still set. The simulated
	// gateway no longer exists (backend #107); the flag is only read so a stale
	// setting is reported instead of silently ignored, and refused in production.
	SimulatedGatewayRequested bool

	// ProviderGatewayGRPCAddr is the integration-ecosystem adapter endpoint that
	// fronts the real Stripe/Adyen/MoMo connectors. The adapter is not built
	// yet; until it is, payments refuses money movement at request time.
	ProviderGatewayGRPCAddr string

	// Outbox relay (ZN-ADR-010 / P0-4): Kafka brokers and poller tuning.
	KafkaBrokers       []string
	OutboxPollInterval time.Duration
	OutboxBatchSize    int

	GracefulShutdownTimeout time.Duration
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50066"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8096"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: POSTGRES_DSN must be supplied explicitly so a
		// missing value fails fast at boot instead of silently downgrading to a
		// plaintext (sslmode=disable) localhost connection. Validate() enforces it.
		PostgresDSN:               os.Getenv("POSTGRES_DSN"),
		IdentityJWKSURL:           envOrDefault("IDENTITY_JWKS_URL", ""),
		RedisAddr:                 envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:             envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                   0,
		EvidenceLedgerGRPCAddr:    os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
		WebhookSigningSecret:      envOrDefault("WEBHOOK_SIGNING_SECRET", ""),
		SimulatedGatewayRequested: os.Getenv("PAYMENTS_ALLOW_SIMULATED_GATEWAY") == "true",
		ProviderGatewayGRPCAddr:   envOrDefault("PROVIDER_GATEWAY_GRPC_ADDR", ""),
		KafkaBrokers:              splitAndTrim(envOrDefault("KAFKA_BROKERS", "")),
		OutboxPollInterval:        durationOrDefault("OUTBOX_POLL_INTERVAL", 5*time.Second),
		OutboxBatchSize:           intOrDefault("OUTBOX_BATCH_SIZE", 100),
		GracefulShutdownTimeout:   15 * time.Second,
	}
}

// Validate enforces the fail-fast invariants that must hold before the service
// accepts traffic. Returns the first violation found.
func (c Config) Validate() error {
	if strings.TrimSpace(c.PostgresDSN) == "" {
		return errors.New("POSTGRES_DSN is required (no insecure default; set a DSN with sslmode=require/verify-full)")
	}
	// The simulated gateway was removed. A production deployment that still
	// asks for it has a stale configuration that expects fake approvals; refuse
	// it so the mistake is visible rather than silently ignored.
	if c.SimulatedGatewayRequested && isProductionEnv(os.Getenv("APP_ENV")) {
		return errors.New("PAYMENTS_ALLOW_SIMULATED_GATEWAY was removed and must not be set when APP_ENV is production")
	}
	// Every payment action records evidence. Production must name the evidence
	// ledger: with no address the service would record nothing, and a localhost
	// default pointed inside the payments container itself (backend #116).
	if strings.TrimSpace(c.EvidenceLedgerGRPCAddr) == "" && isProductionEnv(os.Getenv("APP_ENV")) {
		return errors.New("EVIDENCE_LEDGER_GRPC_ADDR is required when APP_ENV is production")
	}
	return nil
}

// isProductionEnv reports whether APP_ENV names a production deployment.
func isProductionEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "production", "prod":
		return true
	default:
		return false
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
