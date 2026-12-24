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
	RedisAddr       string
	RedisPassword   string
	RedisDB         int

	KafkaBrokers []string

	EvidenceLedgerURL string
	// EvidenceLedgerGRPCAddr is where settlement actions are recorded. Unset,
	// every settlement action is refused (ZN-ADR-012).
	EvidenceLedgerGRPCAddr string
	JurisdictionPolicyURL  string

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
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		RedisAddr:               envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                 0,
		KafkaBrokers:            strings.Split(envOrDefault("KAFKA_BROKERS", "localhost:9092"), ","),
		EvidenceLedgerURL:       envOrDefault("EVIDENCE_LEDGER_URL", "http://evidence-ledger:8080"),
		EvidenceLedgerGRPCAddr:  os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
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
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
