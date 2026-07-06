package config

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

// Well-known, non-secret business keys for the platform-level tenant/brand
// used by the bootstrap super-admin feature. The tenant/brand rows
// themselves get a DB-generated UUID (gen_random_uuid(), same as every
// other tenant) — nobody hardcodes or allocates an ID. Instead, the row is
// looked up by this stable name at boot (see internal/bootstrap/superadmin.go
// resolvePlatformTenant). CLAUDE.md P0-1: multi-region deployments that need
// a distinct platform tenant per region can override the domain suffix.
const (
	DefaultBootstrapPlatformDomainSuffix = "platform.zoikonex.io"
	DefaultBootstrapPlatformBrandCode    = "platform-ops"
	DefaultBootstrapSuperAdminName       = "ZoikoNex Platform Administrator"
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

	// Bootstrap super-admin reconciliation (opt-in per environment). See
	// internal/bootstrap/superadmin.go and BOOTSTRAP.md.
	BootstrapSuperAdminEnabled    bool
	BootstrapSuperAdminEmail      string
	BootstrapSuperAdminPassword   string
	BootstrapSuperAdminFullName   string
	BootstrapPlatformDomainSuffix string
	BootstrapPlatformBrandCode    string
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50051"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8080"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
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

		// Opt-in: disabled unless explicitly turned on per environment.
		BootstrapSuperAdminEnabled:    envBool("BOOTSTRAP_SUPERADMIN_ENABLED", false),
		BootstrapSuperAdminEmail:      os.Getenv("BOOTSTRAP_SUPERADMIN_EMAIL"),
		BootstrapSuperAdminPassword:   os.Getenv("BOOTSTRAP_SUPERADMIN_PASSWORD"),
		BootstrapSuperAdminFullName:   envOrDefault("BOOTSTRAP_SUPERADMIN_FULL_NAME", DefaultBootstrapSuperAdminName),
		BootstrapPlatformDomainSuffix: envOrDefault("BOOTSTRAP_PLATFORM_DOMAIN_SUFFIX", DefaultBootstrapPlatformDomainSuffix),
		BootstrapPlatformBrandCode:    envOrDefault("BOOTSTRAP_PLATFORM_BRAND_CODE", DefaultBootstrapPlatformBrandCode),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
