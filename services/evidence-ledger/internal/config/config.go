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
	// EvidenceSigningKeyPath is the path to the RSA private key PEM file.
	// Leave empty in dev to use an ephemeral key (logged as dev-only).
	EvidenceSigningKeyPath  string
	IdentityJWKSURL         string
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50056"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8093"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable"),
		EvidenceSigningKeyPath:  os.Getenv("EVIDENCE_SIGNING_KEY_PATH"),
		IdentityJWKSURL:         os.Getenv("IDENTITY_JWKS_URL"),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
