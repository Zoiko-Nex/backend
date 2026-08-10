package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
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

	// ─── Outbound gateway (connector invocation) ─────────────────────────────
	// VaultAddr/VaultToken back the credential resolver that turns a connector's
	// stored vault path into usable secret material.
	VaultAddr  string
	VaultToken string
	// AllowDevCredentials permits the environment-variable credential resolver.
	// Local development only — there is no insecure default.
	AllowDevCredentials bool
	// RequireConnectorCertification gates invocation on CERTIFIED operations
	// (v2.2 §11). Default ON: production readiness should be opt-out, not opt-in.
	RequireConnectorCertification bool
	ConnectorDefaultTimeout       time.Duration
	ConnectorMaxAttempts          int

	// ─── Outbound webhooks ───────────────────────────────────────────────────
	// WebhookSecretEncKey seals subscription signing secrets at rest. Required,
	// because HMAC signing needs a recoverable secret (see repository/secretseal).
	WebhookSecretEncKey   string
	WebhookSecretKeyID    string
	WebhookAllowInsecure  bool
	WebhookPollInterval   time.Duration
	WebhookBatchSize      int
	WebhookConcurrency    int
	WebhookRequestTimeout time.Duration
	WebhookPauseAfter     int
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
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		KafkaBrokers:            brokers,
		OutboxPollInterval:      5 * time.Second,
		OutboxBatchSize:         100,
		GracefulShutdownTimeout: 15 * time.Second,

		VaultAddr:           os.Getenv("VAULT_ADDR"),
		VaultToken:          os.Getenv("VAULT_TOKEN"),
		AllowDevCredentials: os.Getenv("ALLOW_DEV_CREDENTIALS") == "true",
		// Opt-out rather than opt-in: forgetting to set a variable must not quietly
		// disable the production certification gate.
		RequireConnectorCertification: os.Getenv("REQUIRE_CONNECTOR_CERTIFICATION") != "false",
		ConnectorDefaultTimeout:       envDuration("CONNECTOR_DEFAULT_TIMEOUT_MS", 5000),
		ConnectorMaxAttempts:          envInt("CONNECTOR_MAX_ATTEMPTS", 3),

		WebhookSecretEncKey:   os.Getenv("WEBHOOK_SECRET_ENC_KEY"),
		WebhookSecretKeyID:    envOrDefault("WEBHOOK_SECRET_KEY_ID", "k1"),
		WebhookAllowInsecure:  os.Getenv("WEBHOOK_ALLOW_INSECURE_CALLBACKS") == "true",
		WebhookPollInterval:   envDuration("WEBHOOK_POLL_INTERVAL_MS", 5000),
		WebhookBatchSize:      envInt("WEBHOOK_BATCH_SIZE", 25),
		WebhookConcurrency:    envInt("WEBHOOK_CONCURRENCY", 8),
		WebhookRequestTimeout: envDuration("WEBHOOK_REQUEST_TIMEOUT_MS", 10000),
		WebhookPauseAfter:     envInt("WEBHOOK_PAUSE_AFTER_FAILURES", 20),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func envDuration(key string, defMillis int) time.Duration {
	return time.Duration(envInt(key, defMillis)) * time.Millisecond
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	if err := configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true"); err != nil {
		return err
	}
	// The outbound gateway and the webhook dispatcher each need a secret that did
	// not exist before this feature. Deliberately NOT fatal: an environment that
	// has not been given them yet must keep serving the connector registry and the
	// DLQ, which have been in production for months. The unconfigured subsystem
	// disables itself and its routes answer 503 — see GatewayEnabled /
	// WebhooksEnabled and the guards in delivery/http. Killing the process to
	// withhold a brand-new feature would be a self-inflicted outage.
	//
	// Misconfiguration, as opposed to absent configuration, is still fatal:
	if c.VaultAddr != "" && c.VaultToken == "" {
		return errors.New("VAULT_TOKEN is required when VAULT_ADDR is set")
	}
	if c.WebhookAllowInsecure && os.Getenv("APP_ENV") == "production" {
		return errors.New("WEBHOOK_ALLOW_INSECURE_CALLBACKS must not be enabled in production")
	}
	return nil
}

// GatewayEnabled reports whether outbound connector invocation can run. Without a
// credential backend there is no way to resolve a connector's vault path, and
// calling a provider unauthenticated would surface as a confusing provider 401.
func (c Config) GatewayEnabled() bool {
	return c.VaultAddr != "" || c.AllowDevCredentials
}

// WebhooksEnabled reports whether outbound webhooks can run. Without a sealing key
// a signing secret could only be stored in the clear, so registration is refused
// rather than done insecurely.
func (c Config) WebhooksEnabled() bool {
	return c.WebhookSecretEncKey != ""
}
