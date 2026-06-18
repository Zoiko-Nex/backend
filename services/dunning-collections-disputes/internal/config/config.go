package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	HTTPAddr        string
	DatabaseURL     string
	RedisURL        string
	IdentityJWKSURL string
	AllowedOrigins  []string
	LogLevel        string
	ServiceName     string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	db := os.Getenv("DATABASE_URL")
	if db == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8095"
	}

	return &Config{
		HTTPAddr:        addr,
		DatabaseURL:     db,
		RedisURL:        os.Getenv("REDIS_URL"),
		IdentityJWKSURL: os.Getenv("IDENTITY_JWKS_URL"),
		AllowedOrigins:  strings.Split(getEnv("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		LogLevel:        getEnv("LOG_LEVEL", "info"),
		ServiceName:     getEnv("SERVICE_NAME", "dunning-collections-disputes"),
	}, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
