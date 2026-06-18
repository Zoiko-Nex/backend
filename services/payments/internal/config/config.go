package config

import (
	"os"
	"strings"
	"time"
)

// Config holds all runtime configuration for the payments service.
type Config struct {
	GRPCAddr        string
	HTTPAddr        string
	AllowedOrigins  []string
	PostgresDSN     string
	IdentityJWKSURL string
	RedisAddr       string
	RedisPassword   string
	RedisDB         int

	// WebhookSigningSecret is the shared secret used to verify HMAC-SHA256
	// signatures on inbound provider webhooks (platform-interface-control §7).
	// Empty in dev → signature verification is skipped with a logged warning.
	WebhookSigningSecret string

	GracefulShutdownTimeout time.Duration
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	return Config{
		GRPCAddr:       envOrDefault("GRPC_ADDR", ":50066"),
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8096"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:    envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"),
		// IDENTITY_JWKS_URL points at the identity-tenancy JWKS endpoint so this
		// service can verify the RS256 JWTs it issues. Empty = dev fallback.
		IdentityJWKSURL:         envOrDefault("IDENTITY_JWKS_URL", ""),
		RedisAddr:               envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                 0,
		WebhookSigningSecret:    envOrDefault("WEBHOOK_SIGNING_SECRET", ""),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
