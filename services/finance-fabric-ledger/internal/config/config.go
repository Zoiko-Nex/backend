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
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50055"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8084"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    envOrDefault("POSTGRES_DSN", "postgres://postgres:zoikonex_dev_secret@localhost:5432/zoikonex_finance?sslmode=disable"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
