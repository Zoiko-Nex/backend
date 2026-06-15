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
	GracefulShutdownTimeout time.Duration
}

func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50057"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8085"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=disable"),
		GracefulShutdownTimeout: 15 * time.Second,
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
