package config

import (
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

type Config struct {
	// IntegrationURL is integration-ecosystem, where carrier usage is read
	// (provisioning.subscriber.usage). Empty turns carrier usage off.
	IntegrationURL  string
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

func Load() Config {
	_ = godotenv.Load()
	// Accept POSTGRES_DSN or DATABASE_URL for backward compatibility with
	// existing docker-compose configuration which uses DATABASE_URL.
	// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
	dsn := envOrDefault("POSTGRES_DSN", os.Getenv("DATABASE_URL"))

	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50064"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8094"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    dsn,
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		IntegrationURL:          os.Getenv("INTEGRATION_URL"),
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
