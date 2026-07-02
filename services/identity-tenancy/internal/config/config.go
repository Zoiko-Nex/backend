package config

import (
	"os"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

// Config holds all runtime configuration for the identity-tenancy service.
type Config struct {
	// gRPC listener address
	GRPCAddr string

	// HTTP REST listener address
	HTTPAddr string

	// CORS allowed origins
	AllowedOrigins []string

	// PostgreSQL connection strings (one per logical domain schema)
	PostgresDSN string

	// Redis connection
	RedisAddr     string
	RedisPassword string
	RedisDB       int

	// Kafka / outbox relay
	KafkaBrokers       []string
	OutboxPollInterval time.Duration
	OutboxBatchSize    int

	// Server behaviour
	GracefulShutdownTimeout time.Duration

	// HMAC key used to sign access-policy records
	PolicyHMACKey string
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50051"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8080"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN:             os.Getenv("POSTGRES_DSN"),
		RedisAddr:               envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                 0,
		KafkaBrokers:            brokers,
		OutboxPollInterval:      5 * time.Second,
		OutboxBatchSize:         100,
		GracefulShutdownTimeout: 15 * time.Second,
		PolicyHMACKey:           envOrDefault("POLICY_HMAC_KEY", "change-me-in-production"),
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
