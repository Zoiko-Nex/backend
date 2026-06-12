package config

import (
	"os"
	"strings"
	"time"
)

// Config holds all runtime configuration for the identity-tenancy service.
type Config struct {
	// gRPC listener address
	GRPCAddr string

	// HTTP REST listener address
	HTTPAddr string

	// CORS allowed origins
	AllowedOrigins []string

	// PostgreSQL connection strings (one per logical domain schema)
	PostgresDSN string

	// Redis connection
	RedisAddr     string
	RedisPassword string
	RedisDB       int

	// Server behaviour
	GracefulShutdownTimeout time.Duration

	// HMAC key used to sign access-policy records
	PolicyHMACKey string
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50051"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8080"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"),
		RedisAddr:               envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                 0,
		GracefulShutdownTimeout: 15 * time.Second,
		PolicyHMACKey:           envOrDefault("POLICY_HMAC_KEY", "change-me-in-production"),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
