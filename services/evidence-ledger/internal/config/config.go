package config

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

type Config struct {
	GRPCAddr       string
	HTTPAddr       string
	AllowedOrigins []string
	PostgresDSN    string
	// EvidenceSigningKeyPath is the path to the RSA private key PEM file.
	// Required in production; empty is allowed only with EvidenceAllowEphemeralKey.
	EvidenceSigningKeyPath string
	// EvidenceTrustedKeysDir holds PEM public keys of rotated-out signing keys so
	// records signed by a previous key still verify after rotation (P0-6).
	EvidenceTrustedKeysDir string
	// EvidenceAllowEphemeralKey permits a throwaway signing key when no key path
	// is set. Dev/CI only — must be false in production (fail closed otherwise).
	EvidenceAllowEphemeralKey bool
	IdentityJWKSURL           string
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
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50056"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8093"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN:             os.Getenv("POSTGRES_DSN"),
		EvidenceSigningKeyPath:    os.Getenv("EVIDENCE_SIGNING_KEY_PATH"),
		EvidenceTrustedKeysDir:    os.Getenv("EVIDENCE_TRUSTED_KEYS_DIR"),
		EvidenceAllowEphemeralKey: os.Getenv("EVIDENCE_ALLOW_EPHEMERAL_KEY") == "true",
		IdentityJWKSURL:           os.Getenv("IDENTITY_JWKS_URL"),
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
//
// With APP_ENV=production it also requires a persistent signing key: an
// ephemeral key is discarded on restart, after which every earlier record fails
// verification and is reported as tampered (backend #148).
func (c Config) Validate() error {
	if err := configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true"); err != nil {
		return err
	}
	if isProductionEnv(os.Getenv("APP_ENV")) {
		if c.EvidenceAllowEphemeralKey {
			return errors.New("EVIDENCE_ALLOW_EPHEMERAL_KEY must not be enabled when APP_ENV is production")
		}
		if strings.TrimSpace(c.EvidenceSigningKeyPath) == "" {
			return errors.New("EVIDENCE_SIGNING_KEY_PATH is required when APP_ENV is production (persistent RSA private key PEM)")
		}
	}
	return nil
}

// isProductionEnv reports whether APP_ENV names a production deployment.
func isProductionEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "production", "prod":
		return true
	default:
		return false
	}
}
