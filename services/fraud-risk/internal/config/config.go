package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
)

// Config holds all runtime configuration for the fraud-risk service.
type Config struct {
	GRPCAddr        string
	HTTPAddr        string
	AllowedOrigins  []string
	PostgresDSN     string
	IdentityJWKSURL string
	RedisAddr       string
	RedisPassword   string
	RedisDB         int

	// Vault is the personal data vault, which keeps the contact details of
	// public fraud reports. Incomplete: no report is taken online.
	Vault serviceclient.Config
	// TrustedProxies are our own load balancers: only they may name the sender.
	TrustedProxies []netip.Prefix
	proxyError     error

	// ─── AI Scorer ──────────────────────────────────────────────────────────
	// HTTP endpoint of the external AI fraud-scoring model.
	// Empty = no scorer: every signal is stored UNSCORED for manual review.
	AIScorerURL     string
	AIScorerTimeout time.Duration

	// ─── Kafka ──────────────────────────────────────────────────────────────
	// Comma-separated broker addresses. Empty = Kafka disabled (dev mode).
	KafkaBrokers        []string
	KafkaGroupID        string
	KafkaConsumerTopics []string

	// ─── Outbox Poller ──────────────────────────────────────────────────────
	OutboxPollInterval time.Duration
	OutboxBatchSize    int

	// ─── Auto-Escalation ────────────────────────────────────────────────────
	// Cases with AI risk score >= this threshold are automatically escalated.
	// AI guardrail: escalation only — no direct suspension, refund, etc.
	AutoEscalationThreshold int

	GracefulShutdownTimeout time.Duration
}

// DefaultKafkaTopics are the cross-domain event topics consumed by fraud-risk.
var DefaultKafkaTopics = []string{
	"usage.record.normalised.v1",
	"provisioning.sim.activated.v1",
	"payment.capture.succeeded.v1",
	"customer.account.suspended.v1",
	"kyc.case.rejected.v1",
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	kafkaBrokers := envOrDefault("KAFKA_BROKERS", "")
	var brokers []string
	if kafkaBrokers != "" {
		brokers = strings.Split(kafkaBrokers, ",")
	}

	consumerTopics := envOrDefault("KAFKA_CONSUMER_TOPICS", "")
	var topics []string
	if consumerTopics != "" {
		topics = strings.Split(consumerTopics, ",")
	} else {
		topics = DefaultKafkaTopics
	}

	proxies, proxyErr := parseProxies(os.Getenv("TRUSTED_PROXY_CIDRS"))

	return Config{
		Vault: serviceclient.Config{BaseURL: os.Getenv("IDENTITY_URL"), TokenURL: os.Getenv("IDENTITY_TOKEN_URL"),
			ClientID: os.Getenv("PII_CLIENT_ID"), ClientSecret: os.Getenv("PII_CLIENT_SECRET")},
		TrustedProxies: proxies, proxyError: proxyErr,
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50061"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8090"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL: envOrDefault("IDENTITY_JWKS_URL", ""),
		RedisAddr:       envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:   envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:         0,

		// AI Scorer
		AIScorerURL:     envOrDefault("AI_SCORER_URL", ""),
		AIScorerTimeout: parseDuration(envOrDefault("AI_SCORER_TIMEOUT", "5s"), 5*time.Second),

		// Kafka
		KafkaBrokers:        brokers,
		KafkaGroupID:        envOrDefault("KAFKA_GROUP_ID", "fraud-risk-consumer"),
		KafkaConsumerTopics: topics,

		// Outbox Poller
		OutboxPollInterval: parseDuration(envOrDefault("OUTBOX_POLL_INTERVAL", "2s"), 2*time.Second),
		OutboxBatchSize:    parseInt(envOrDefault("OUTBOX_BATCH_SIZE", "50"), 50),

		// Auto-Escalation
		AutoEscalationThreshold: parseInt(envOrDefault("AUTO_ESCALATION_THRESHOLD", "85"), 85),

		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func parseProxies(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, v := range strings.Split(list, ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		p, err := netip.ParsePrefix(v)
		if err != nil || p.Bits() == 0 {
			return nil, fmt.Errorf("TRUSTED_PROXY_CIDRS: %q is not a range of our own proxies", v)
		}
		out = append(out, p)
	}
	return out, nil
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func parseDuration(s string, fallback time.Duration) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return fallback
	}
	return d
}

func parseInt(s string, fallback int) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return v
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	if c.proxyError != nil {
		return c.proxyError
	}
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
