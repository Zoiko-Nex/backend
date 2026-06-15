package config

import (
	"os"
	"strings"
	"time"
)

// Config holds all runtime configuration for the fraud-risk service.
type Config struct {
	// gRPC listener address
	GRPCAddr string

	// HTTP REST listener address
	HTTPAddr string

	// CORS allowed origins
	AllowedOrigins []string

	// PostgreSQL connection string
	PostgresDSN string

	// Redis connection
	RedisAddr     string
	RedisPassword string
	RedisDB       int

	// Server behaviour
	GracefulShutdownTimeout time.Duration
}

// Load reads Config from environment variables, applying defaults where needed.
func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50061"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8081"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"),
		RedisAddr:               envOrDefault("REDIS_ADDR", "localhost:6379"),
		RedisPassword:           envOrDefault("REDIS_PASSWORD", ""),
		RedisDB:                 0,
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
