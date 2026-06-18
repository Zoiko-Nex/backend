package config

import (
	"os"
	"strings"
	"time"
)

type Config struct {
	Env                     string
	GRPCAddr                string
	HTTPAddr                string
	AllowedOrigins          []string
	PostgresDSN             string
	IdentityJWKSURL         string
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		Env:                     envOrDefault("GO_ENV", envOrDefault("APP_ENV", "local")),
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50057"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8085"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable"),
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
