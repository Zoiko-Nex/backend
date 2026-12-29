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
	// KYCURL is custmr-lfc-kyc's HTTP base URL. Activation asks it for the
	// customer's KYC case; unset means every activation is refused (503).
	KYCURL string
	// EvidenceLedgerGRPCAddr is the Evidence Ledger's gRPC address. Unset, the
	// service still boots, but every line-protection write is refused (D08 A6).
	EvidenceLedgerGRPCAddr  string
	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50052"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8081"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs that identity-tenancy issues. Empty =
		// dev fallback (self-generated key; identity tokens will not verify).
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		KYCURL:                  os.Getenv("KYC_URL"),
		EvidenceLedgerGRPCAddr:  os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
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
