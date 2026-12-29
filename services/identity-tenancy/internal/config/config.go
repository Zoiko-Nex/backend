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

	// Personal data vault (ZN-ADR-013): Vault's address and a token that may
	// only use the transit keys named pii-*. Either unset: the vault is off.
	VaultAddr     string
	PIIVaultToken string

	// Bootstrap super-admin reconciliation (opt-in per environment). See
	// internal/bootstrap/superadmin.go and BOOTSTRAP.md.
	BootstrapSuperAdminEnabled    bool
	BootstrapSuperAdminEmail      string
	BootstrapSuperAdminPassword   string
	BootstrapSuperAdminFullName   string
	BootstrapPlatformDomainSuffix string
	BootstrapPlatformBrandCode    string

	// SMTP / outbound mail. When SMTPHost is empty the service falls back to a
	// log-only mailer (invite links are written to logs, nothing is sent) so
	// local dev works without credentials. See packages/platform/mailer.
	SMTPHost        string
	SMTPPort        string
	SMTPUsername    string
	SMTPPassword    string
	SMTPFromAddress string
	SMTPFromName    string
	SMTPUseTLS      bool // implicit TLS (port 465). false => STARTTLS (587).

	// Public base URL of the frontend, used to build invite-acceptance links
	// (e.g. {AppBaseURL}/accept-invite?token=...).
	AppBaseURL string

	// How long a user invite stays valid before it must be reissued.
	InviteTTL time.Duration
}

// DefaultGRPCAddr binds the gRPC server to loopback only. Temporary
// containment: the gRPC services (tenancy, users, credentials, machine
// identity, authorization, audit) do not yet authenticate their callers, so
// they must not be reachable from other containers or hosts. Overriding
// GRPC_ADDR with a non-loopback address re-exposes them. Remove this only
// together with authenticated gRPC (mTLS plus per-RPC authorization).
const DefaultGRPCAddr = "127.0.0.1:50051"

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", DefaultGRPCAddr),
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

		VaultAddr:     strings.TrimSpace(os.Getenv("VAULT_ADDR")),
		PIIVaultToken: strings.TrimSpace(os.Getenv("PII_VAULT_TOKEN")),

		// Opt-in: disabled unless explicitly turned on per environment.
		BootstrapSuperAdminEnabled:    envBool("BOOTSTRAP_SUPERADMIN_ENABLED", false),
		BootstrapSuperAdminEmail:      os.Getenv("BOOTSTRAP_SUPERADMIN_EMAIL"),
		BootstrapSuperAdminPassword:   os.Getenv("BOOTSTRAP_SUPERADMIN_PASSWORD"),
		BootstrapSuperAdminFullName:   envOrDefault("BOOTSTRAP_SUPERADMIN_FULL_NAME", DefaultBootstrapSuperAdminName),
		BootstrapPlatformDomainSuffix: envOrDefault("BOOTSTRAP_PLATFORM_DOMAIN_SUFFIX", DefaultBootstrapPlatformDomainSuffix),
		BootstrapPlatformBrandCode:    envOrDefault("BOOTSTRAP_PLATFORM_BRAND_CODE", DefaultBootstrapPlatformBrandCode),

		SMTPHost:        os.Getenv("SMTP_HOST"),
		SMTPPort:        envOrDefault("SMTP_PORT", "465"),
		SMTPUsername:    os.Getenv("SMTP_USERNAME"),
		SMTPPassword:    os.Getenv("SMTP_PASSWORD"),
		SMTPFromAddress: envOrDefault("SMTP_FROM_ADDRESS", "info@zoikonex.com"),
		SMTPFromName:    envOrDefault("SMTP_FROM_NAME", "ZoikoNex"),
		SMTPUseTLS:      envBool("SMTP_USE_TLS", true),

		AppBaseURL: envOrDefault("APP_BASE_URL", "http://localhost:3000"),
		InviteTTL:  envDuration("INVITE_TTL", 72*time.Hour),
	}
}

// envDuration parses a Go duration string (e.g. "72h", "30m") from the
// environment, falling back to def on unset or parse error.
func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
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
