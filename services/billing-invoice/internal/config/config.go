package config

import (
	"os"
	"strings"
	"time"
)

type Config struct {
	GRPCAddr                string
	HTTPAddr                string
	AllowedOrigins          []string
	PostgresDSN             string
	IdentityJWKSURL         string
	TaxJurisdictionGRPCAddr string
	TaxJurisdictionURL      string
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
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50058"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8092"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgresql://postgres:zoiko23%40nex@db.brsvaseqdbcztqrwzstt.supabase.co:5432/postgres"),
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		TaxJurisdictionGRPCAddr: envOrDefault("TAX_JURISDICTION_GRPC_ADDR", "localhost:50065"),
		TaxJurisdictionURL:      envOrDefault("TAX_JURISDICTION_URL", "http://localhost:8089"),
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
