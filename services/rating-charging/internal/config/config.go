package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	GRPCAddr                string
	HTTPAddr                string
	AllowedOrigins          []string
	PostgresDSN             string
	GracefulShutdownTimeout time.Duration
	KafkaBrokers            []string
	OutboxPollInterval      time.Duration
	OutboxBatchSize         int
}

func Load() Config {
	return Config{
		GRPCAddr:                envOrDefault("GRPC_ADDR", ":50057"),
		HTTPAddr:                envOrDefault("HTTP_ADDR", ":8085"),
		AllowedOrigins:          strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		PostgresDSN:             envOrDefault("POSTGRES_DSN", "postgresql://postgres:zoikonex_dev_secret@localhost:5432/zoikonex?sslmode=require"),
		GracefulShutdownTimeout: 15 * time.Second,
		KafkaBrokers:            strings.Split(envOrDefault("KAFKA_BROKERS", ""), ","),
		OutboxPollInterval:      durationOrDefault("OUTBOX_POLL_INTERVAL", 5*time.Second),
		OutboxBatchSize:         intOrDefault("OUTBOX_BATCH_SIZE", 100),
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func durationOrDefault(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func intOrDefault(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
