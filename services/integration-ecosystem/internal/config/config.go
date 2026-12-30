package config

import (
	"errors"
	"fmt"
	"net/netip"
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

	// LedgerURL and LedgerServiceToken back the third leg of INT-REC-001.
	//
	// The reconciliation runner is a background process, so there is no inbound
	// caller whose token it could relay the way billing does when it calls
	// tax-jurisdiction. It needs a credential of its own.
	//
	// Absent either value, the ledger leg reports itself unavailable and a run
	// compares the two legs it has, recorded INCOMPLETE_COVERAGE rather than
	// MATCHED. That is deliberate: a deployment that has simply not been given a
	// token should degrade visibly, not produce a stream of failed runs.
	LedgerURL          string
	LedgerServiceToken string

	// Line protection (D08, backend #196): customer-account decides port-out
	// validations and SIM-change checks, and this service asks it as its
	// platform service account. All four must be set; otherwise every port-out
	// is held and every SIM change refused.
	CustomerAccountURL         string
	IdentityTokenURL           string
	LineProtectionClientID     string
	LineProtectionClientSecret string
	// VaultMount is the KV v2 mount credentials are written under. Paths are
	// derived from tenant + connector + environment, never caller-supplied.
	VaultMount string
	// AppBaseURL is the console's address, used for the link in on-call messages.
	AppBaseURL string
	// OnCallHeartbeatURL is called every minute while the on-call checker works.
	// It belongs to a monitor outside ZoikoNex, which reports a missed call.
	OnCallHeartbeatURL string
	// SubscriberHashKey keys the HMAC under which subscriber identifiers
	// (MSISDN, ICCID) are stored for the UAT allowlist and per-subscriber rate
	// limits. At least 32 bytes. Absent, those checks refuse rather than pass.
	SubscriberHashKey string
	// PublicCallbackBaseURL is the externally reachable base for provider
	// callback URLs (e.g. https://api.zoikonex.com).
	PublicCallbackBaseURL string
	// CallbackTrustedProxyCIDRs are our own proxies; X-Forwarded-For is
	// honoured only from them.
	CallbackTrustedProxyCIDRs []string
	// AllowDevCredentials permits the environment-variable credential resolver.
	// Local development only — there is no insecure default.
	AllowDevCredentials bool
	// RequireConnectorCertification gates invocation on CERTIFIED operations
	// (v2.2 §11). Default ON: production readiness should be opt-out, not opt-in.
	RequireConnectorCertification bool
	ConnectorDefaultTimeout       time.Duration
	ConnectorMaxAttempts          int
	// OAuth2TokenRefreshMargin renews an OAUTH2_CLIENT_CREDENTIALS token this
	// long before it expires (never more than half its lifetime).
	OAuth2TokenRefreshMargin time.Duration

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
	// §8.2 bulkheads. The breaker thresholds and the 24-hour recovery window are
	// deliberately NOT configurable — they are directive constants in
	// domain/webhook, so no environment can weaken a P0 control by config.
	WebhookPerEndpointConcurrency int
	WebhookPerTenantConcurrency   int
	// INT-API-019 bulkheads on outbound provider calls: in-flight attempts per
	// connector and per tenant, per replica. The breaker thresholds are the same
	// directive constants as above and equally not configurable.
	ConnectorPerConnectorConcurrency int
	ConnectorPerTenantConcurrency    int

	// ─── Egress / SSRF policy (§9.1) ─────────────────────────────────────────
	// EgressAllowPrivate permits otherwise-blocked address ranges. Test and local
	// development only: an httptest server listens on 127.0.0.1.
	EgressAllowPrivate bool
	// EgressBlockedCIDRs are the Zoiko internal service/DNS ranges §9.1 requires
	// be refused. Supplied by platform egress policy rather than hardcoded, so
	// the application list and the firewall list can be kept in step.
	EgressBlockedCIDRs []string
}

// MaxConnectorAttempts is the most CONNECTOR_MAX_ATTEMPTS may be; it equals
// invocation.MaxAttemptsCeiling.
const MaxConnectorAttempts = 3

// ShutdownDrain is how long a stopping process waits for requests in flight.
// A provider write cut off mid-call leaves its outcome unknown until someone
// reconciles it, so the drain covers the longest write: one attempt of at most
// 2 minutes, renewed once on a refused token, each with a Nexus login of at
// most 60 s, plus 30 s to record the result. A read still running at the end
// is abandoned, which changes nothing. Idle, the process stops at once. The
// container's stop_grace_period must exceed this.
const ShutdownDrain = 2*(2*time.Minute+60*time.Second) + 30*time.Second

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
		GracefulShutdownTimeout: ShutdownDrain,

		VaultAddr:          os.Getenv("VAULT_ADDR"),
		LedgerURL:          os.Getenv("LEDGER_URL"),
		LedgerServiceToken: os.Getenv("LEDGER_SERVICE_TOKEN"),

		CustomerAccountURL:         os.Getenv("CUSTOMER_ACCOUNT_URL"),
		IdentityTokenURL:           os.Getenv("IDENTITY_TOKEN_URL"),
		LineProtectionClientID:     os.Getenv("LINE_PROTECTION_CLIENT_ID"),
		LineProtectionClientSecret: os.Getenv("LINE_PROTECTION_CLIENT_SECRET"),
		VaultMount:                 envOrDefault("VAULT_MOUNT", "zoikonex"),
		SubscriberHashKey:          os.Getenv("SUBSCRIBER_HASH_KEY"),
		AppBaseURL:                 os.Getenv("APP_BASE_URL"),
		OnCallHeartbeatURL:         os.Getenv("ONCALL_HEARTBEAT_URL"),
		PublicCallbackBaseURL:      os.Getenv("PUBLIC_CALLBACK_BASE_URL"),
		CallbackTrustedProxyCIDRs:  splitNonEmpty(os.Getenv("CALLBACK_TRUSTED_PROXY_CIDRS")),
		VaultToken:                 os.Getenv("VAULT_TOKEN"),
		AllowDevCredentials:        os.Getenv("ALLOW_DEV_CREDENTIALS") == "true",
		// Opt-out rather than opt-in: forgetting to set a variable must not quietly
		// disable the production certification gate.
		RequireConnectorCertification: os.Getenv("REQUIRE_CONNECTOR_CERTIFICATION") != "false",
		ConnectorDefaultTimeout:       envDuration("CONNECTOR_DEFAULT_TIMEOUT_MS", 5000),
		ConnectorMaxAttempts:          envInt("CONNECTOR_MAX_ATTEMPTS", 3),
		OAuth2TokenRefreshMargin:      envDuration("OAUTH2_TOKEN_REFRESH_MARGIN_MS", 300000),

		WebhookSecretEncKey:   os.Getenv("WEBHOOK_SECRET_ENC_KEY"),
		WebhookSecretKeyID:    envOrDefault("WEBHOOK_SECRET_KEY_ID", "k1"),
		WebhookAllowInsecure:  os.Getenv("WEBHOOK_ALLOW_INSECURE_CALLBACKS") == "true",
		WebhookPollInterval:   envDuration("WEBHOOK_POLL_INTERVAL_MS", 5000),
		WebhookBatchSize:      envInt("WEBHOOK_BATCH_SIZE", 25),
		WebhookConcurrency:    envInt("WEBHOOK_CONCURRENCY", 8),
		WebhookRequestTimeout: envDuration("WEBHOOK_REQUEST_TIMEOUT_MS", 10000),
		// §8.2 default: 10 in-flight per endpoint.
		WebhookPerEndpointConcurrency:    envInt("WEBHOOK_PER_ENDPOINT_CONCURRENCY", 10),
		WebhookPerTenantConcurrency:      envInt("WEBHOOK_PER_TENANT_CONCURRENCY", 50),
		ConnectorPerConnectorConcurrency: envInt("CONNECTOR_PER_CONNECTOR_CONCURRENCY", 10),
		ConnectorPerTenantConcurrency:    envInt("CONNECTOR_PER_TENANT_CONCURRENCY", 50),

		EgressAllowPrivate: os.Getenv("EGRESS_ALLOW_PRIVATE_ADDRESSES") == "true",
		EgressBlockedCIDRs: splitNonEmpty(os.Getenv("EGRESS_BLOCKED_CIDRS")),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// splitNonEmpty parses a comma-separated list, dropping blanks so a trailing
// comma or an empty variable yields no entries rather than an empty-string entry.
func splitNonEmpty(v string) []string {
	if strings.TrimSpace(v) == "" {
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
	for _, cidr := range c.CallbackTrustedProxyCIDRs {
		p, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil {
			return fmt.Errorf("CALLBACK_TRUSTED_PROXY_CIDRS: %q is not a CIDR", cidr)
		}
		if p.Bits() == 0 {
			// Trusting every address as a proxy lets any caller choose the
			// source the callback allowlist checks.
			return fmt.Errorf("CALLBACK_TRUSTED_PROXY_CIDRS: %q trusts every address", cidr)
		}
	}
	if c.PublicCallbackBaseURL != "" && !strings.HasPrefix(c.PublicCallbackBaseURL, "https://") {
		return errors.New("PUBLIC_CALLBACK_BASE_URL must be https")
	}
	if c.SubscriberHashKey != "" && len(c.SubscriberHashKey) < 32 {
		return errors.New("SUBSCRIBER_HASH_KEY must be at least 32 bytes")
	}
	// The idempotency stale thresholds (15 min) assume a call ends well within
	// them; more attempts would let a live call be taken for an interrupted one.
	// Zero or less keeps meaning "the default" (3).
	if c.ConnectorMaxAttempts > MaxConnectorAttempts {
		return fmt.Errorf("CONNECTOR_MAX_ATTEMPTS must be at most %d, got %d", MaxConnectorAttempts, c.ConnectorMaxAttempts)
	}
	// Dev-only escape hatches are refused in production. "Production" is
	// anything not explicitly a dev/test APP_ENV (IntegrationEnvironment), so
	// an unset APP_ENV cannot switch them on. Each one silently weakens a
	// control: env-var secrets instead of Vault, plain-HTTP webhook callbacks,
	// outbound calls to private addresses (SSRF), self-minted JWT keys.
	if c.IntegrationEnvironment() == "PRODUCTION" {
		for _, flag := range []struct {
			name string
			on   bool
		}{
			{"WEBHOOK_ALLOW_INSECURE_CALLBACKS", c.WebhookAllowInsecure},
			{"ALLOW_DEV_CREDENTIALS", c.AllowDevCredentials},
			{"EGRESS_ALLOW_PRIVATE_ADDRESSES", c.EgressAllowPrivate},
			{"ALLOW_DEV_JWT", os.Getenv("ALLOW_DEV_JWT") == "true"},
		} {
			if flag.on {
				return fmt.Errorf("%s must not be enabled in production (APP_ENV=%q)", flag.name, os.Getenv("APP_ENV"))
			}
		}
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

// IntegrationEnvironment reports which endpoint rows may authenticate traffic in
// this deployment: SANDBOX or PRODUCTION.
//
// INT-LCM-010 requires that production credentials cannot authenticate to
// sandbox and sandbox credentials cannot authenticate to production. Selecting
// the endpoint row by environment is what enforces that on the inbound path, so
// this value has to be decided once here rather than defaulted per call site.
//
// Anything other than an explicit non-production APP_ENV resolves to PRODUCTION.
// Defaulting the other way would mean an unset variable quietly widened which
// secrets are accepted.
func (c Config) IntegrationEnvironment() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV"))) {
	case "sandbox", "development", "dev", "local", "test":
		return "SANDBOX"
	default:
		return "PRODUCTION"
	}
}

// LedgerReadable reports whether the ledger leg of reconciliation can be read.
//
// Both values or neither. A URL with no token would fail every call with a 401,
// and a token with no URL has nothing to authenticate to — either half alone is
// misconfiguration presenting as a coverage gap.
func (c Config) LedgerReadable() bool {
	return strings.TrimSpace(c.LedgerURL) != "" && strings.TrimSpace(c.LedgerServiceToken) != ""
}
