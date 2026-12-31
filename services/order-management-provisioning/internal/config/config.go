package config

import (
	"os"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

type Config struct {
	GRPCAddr                string
	HTTPAddr                string
	AllowedOrigins          []string
	PostgresDSN             string
	IdentityJWKSURL         string
	CustomerAccountURL      string
	CatalogueURL            string
	BillingURL              string
	TemporalHostPort        string
	TemporalTaskQueue       string
	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
	GracefulShutdownTimeout time.Duration

	// EvidenceLedgerGRPCAddr is the Evidence Ledger's internal gRPC address.
	// Manual fulfilment completion records evidence there (issue #68). When it
	// is empty, completion is refused (503) unless AllowNoopEvidence is set.
	EvidenceLedgerGRPCAddr string
	// AllowNoopEvidence (ORDERING_ALLOW_NOOP_EVIDENCE=true) substitutes the
	// platform NoOpClient when no ledger address is configured. Local
	// development only: the NoOpClient records nothing.
	AllowNoopEvidence bool

	// Retail order activation (approved 2026-12-18). The Integration
	// Ecosystem's base URL, identity-tenancy's token endpoint, and the file
	// (a mounted secret) holding each brand's machine credential. With any of
	// them unset, activation is refused (503) and nothing is created.
	IntegrationEcosystemURL string
	IdentityTokenURL        string
	ProviderCredentialsFile string
	// CatalogueCredentialsFile (issue #230) holds each brand's separate
	// catalogue machine credential (scope catalogue:carrier_codes:read), a
	// read-only mounted secret. Never the provider gateway's credentials.
	CatalogueCredentialsFile string
	ActivationWorkerInterval time.Duration
}

func Load() Config {
	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50054"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8083"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset. CLAUDE.md §15.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:    envOrDefault("IDENTITY_JWKS_URL", ""),
		CustomerAccountURL: envOrDefault("CUSTOMER_ACCOUNT_URL", "http://customer-account:8081"),
		// Product catalogue sellability check (issue #226). Every order item,
		// provisioning record and activation naming a product is refused
		// unless the catalogue at this URL answers that it is sellable.
		CatalogueURL: envOrDefault("CATALOGUE_URL", "http://product-catalogue-commercial:8082"),
		// Asked only before existing lines are taken back out (#193).
		BillingURL: envOrDefault("BILLING_URL", "http://billing-invoice:8092"),
		// Temporal connection. Optional in dev: if unreachable the service still
		// serves HTTP/gRPC and only the saga worker is disabled.
		TemporalHostPort:         envOrDefault("TEMPORAL_HOSTPORT", "temporal:7233"),
		TemporalTaskQueue:        envOrDefault("TEMPORAL_TASK_QUEUE", "ORDER_TASK_QUEUE"),
		KafkaBrokers:             brokers,
		OutboxPollInterval:       5 * time.Second,
		OutboxBatchSize:          100,
		GracefulShutdownTimeout:  15 * time.Second,
		EvidenceLedgerGRPCAddr:   os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
		AllowNoopEvidence:        os.Getenv("ORDERING_ALLOW_NOOP_EVIDENCE") == "true",
		IntegrationEcosystemURL:  os.Getenv("ORDERING_INTEGRATION_ECOSYSTEM_URL"),
		IdentityTokenURL:         os.Getenv("ORDERING_IDENTITY_TOKEN_URL"),
		ProviderCredentialsFile:  os.Getenv("ORDERING_PROVIDER_CREDENTIALS_FILE"),
		CatalogueCredentialsFile: os.Getenv("ORDERING_CATALOGUE_CREDENTIALS_FILE"),
		ActivationWorkerInterval: durationOrDefault("ORDERING_ACTIVATION_WORKER_INTERVAL", 15*time.Second),
	}
}

func durationOrDefault(key string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(key)); err == nil && d > 0 {
		return d
	}
	return def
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
