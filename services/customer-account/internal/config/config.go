package config

import (
	"os"
	"strings"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
	"github.com/zoiko/zoikonex/packages/platform/serviceclient"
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
	EvidenceLedgerGRPCAddr string
	// The personal data vault (ZN-ADR-013) and this service's account for it.
	// Any of the four unset: contact details cannot be stored, verified, used
	// for an alert or erased.
	Vault serviceclient.Config
	// BillingURL gives the PDF of a bill that is emailed, to the same account.
	BillingURL string
	// OrderingURL tells the customer search whose SIM, line or order something is.
	// These three and BillingURL also give the customer page what a customer has.
	OrderingURL, PaymentsURL, FraudRiskURL string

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
		IdentityJWKSURL:        envOrDefault("IDENTITY_JWKS_URL", ""),
		KYCURL:                 os.Getenv("KYC_URL"),
		EvidenceLedgerGRPCAddr: os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
		Vault: serviceclient.Config{BaseURL: os.Getenv("IDENTITY_URL"), TokenURL: os.Getenv("IDENTITY_TOKEN_URL"),
			ClientID: os.Getenv("PII_CLIENT_ID"), ClientSecret: os.Getenv("PII_CLIENT_SECRET")},
		BillingURL:              envOrDefault("BILLING_URL", "http://billing-invoice:8092"),
		OrderingURL:             envOrDefault("ORDERING_URL", "http://order-management-provisioning:8083"),
		PaymentsURL:             envOrDefault("PAYMENTS_URL", "http://payments:8096"),
		FraudRiskURL:            envOrDefault("FRAUD_RISK_URL", "http://fraud-risk:8090"),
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
