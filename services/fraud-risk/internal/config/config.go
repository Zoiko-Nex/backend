package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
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

	// ─── AI Scorer ──────────────────────────────────────────────────────────
	// HTTP endpoint of the external AI fraud-scoring model.
	// Empty = NoOpScorer fallback (dev mode).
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

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50061"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8090"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=require"),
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
	if strings.TrimSpace(c.PostgresDSN) == "" {
		return fmt.Errorf("POSTGRES_DSN is required (no insecure default; use sslmode=require or verify-full)")
	}
	if os.Getenv("ALLOW_INSECURE_DB") != "true" && strings.Contains(c.PostgresDSN, "sslmode=disable") {
		return fmt.Errorf("POSTGRES_DSN uses sslmode=disable (plaintext); set sslmode=require, or ALLOW_INSECURE_DB=true for local dev only")
	}
	return nil
}
