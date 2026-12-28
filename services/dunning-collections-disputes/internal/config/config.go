package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	HTTPAddr           string
	DatabaseURL        string
	RedisURL           string
	IdentityJWKSURL    string
	AllowedOrigins     []string
	LogLevel           string
	ServiceName        string
	KafkaBrokers       []string
	OutboxPollInterval time.Duration
	OutboxBatchSize    int

	// The missed-payment schedule (backend #227). Until these are set the
	// service starts and the schedule is off.
	BillingURL             string
	FraudRiskURL           string
	CustomerAccountURL     string
	IdentityTokenURL       string
	DunningClientID        string
	DunningClientSecret    string
	EvidenceLedgerGRPCAddr string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	db := os.Getenv("DATABASE_URL")
	if db == "" {
		// Try POSTGRES_DSN as fallback
		db = os.Getenv("POSTGRES_DSN")
		if db == "" {
			return nil, fmt.Errorf("DATABASE_URL or POSTGRES_DSN is required")
		}
	}
	// Fail closed on plaintext DB connections outside local dev.
	if os.Getenv("ALLOW_INSECURE_DB") != "true" && strings.Contains(db, "sslmode=disable") {
		return nil, fmt.Errorf("database DSN uses sslmode=disable (plaintext); set sslmode=require, or ALLOW_INSECURE_DB=true for local dev only")
	}

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8095"
	}

	brokersVal := os.Getenv("KAFKA_BROKERS")
	var brokers []string
	if brokersVal != "" {
		brokers = strings.Split(brokersVal, ",")
	}

	pollIntervalVal := getEnv("KAFKA_OUTBOX_POLL_INTERVAL", "5s")
	pollInterval, err := time.ParseDuration(pollIntervalVal)
	if err != nil {
		pollInterval = 5 * time.Second
	}

	return &Config{
		HTTPAddr:           addr,
		DatabaseURL:        db,
		RedisURL:           os.Getenv("REDIS_URL"),
		IdentityJWKSURL:    os.Getenv("IDENTITY_JWKS_URL"),
		AllowedOrigins:     strings.Split(getEnv("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		LogLevel:           getEnv("LOG_LEVEL", "info"),
		ServiceName:        getEnv("SERVICE_NAME", "dunning-collections-disputes"),
		KafkaBrokers:       brokers,
		OutboxPollInterval: pollInterval,
		OutboxBatchSize:    100,

		BillingURL:             getEnv("BILLING_URL", "http://billing-invoice:8092"),
		FraudRiskURL:           getEnv("FRAUD_RISK_URL", "http://fraud-risk:8090"),
		CustomerAccountURL:     getEnv("CUSTOMER_ACCOUNT_URL", "http://customer-account:8081"),
		IdentityTokenURL:       os.Getenv("IDENTITY_TOKEN_URL"),
		DunningClientID:        os.Getenv("DUNNING_CLIENT_ID"),
		DunningClientSecret:    os.Getenv("DUNNING_CLIENT_SECRET"),
		EvidenceLedgerGRPCAddr: os.Getenv("EVIDENCE_LEDGER_GRPC_ADDR"),
	}, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
