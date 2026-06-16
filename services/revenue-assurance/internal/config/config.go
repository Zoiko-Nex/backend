package config

import (
	"os"
	"strings"
	"time"
)

// Config holds all runtime configuration for the revenue-assurance service.
type Config struct {
	GRPCAddr       string
	HTTPAddr       string
	AllowedOrigins []string
	PostgresDSN    string
	RedisAddr      string
	RedisPassword  string
	RedisDB        int

	GracefulShutdownTimeout time.Duration
}

// Load reads Config from environment variables, applying defaults.
func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50062"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8082"),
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
