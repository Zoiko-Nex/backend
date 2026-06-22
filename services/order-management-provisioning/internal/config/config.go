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
	TemporalHostPort        string
	TemporalTaskQueue       string
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50054"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8083"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL: envOrDefault("IDENTITY_JWKS_URL", ""),
		// Temporal connection. Optional in dev: if unreachable the service still
		// serves HTTP/gRPC and only the saga worker is disabled.
		TemporalHostPort:        envOrDefault("TEMPORAL_HOSTPORT", "temporal:7233"),
		TemporalTaskQueue:       envOrDefault("TEMPORAL_TASK_QUEUE", "ORDER_TASK_QUEUE"),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
