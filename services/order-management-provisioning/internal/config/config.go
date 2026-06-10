package config

import (
	"os"
	"time"
)

type Config struct {
	GRPCAddr                string
	HTTPAddr                string
	PostgresDSN             string
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50054"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8083"),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgres://postgres:postgres@localhost:5432/zoikonex?sslmode=disable"),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
