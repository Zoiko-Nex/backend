package config

import (
	"os"
	"strings"

	"github.com/zoiko/zoikonex/packages/platform/configguard"
)

// Config holds all runtime configuration for the request-forms service.
type Config struct {
	HTTPAddr       string
	AllowedOrigins []string
	PostgresDSN    string

	// Notification settings.
	AdminEmail   string
	SMTPHost     string
	SMTPPort     string
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
	SMTPUseTLS   bool
}

// Load reads Config from environment variables, applying defaults where safe.
func Load() Config {
	return Config{
		HTTPAddr:       envOrDefault("HTTP_ADDR", ":8099"),
		AllowedOrigins: strings.Split(envOrDefault("ALLOWED_ORIGINS", "http://localhost:3000"), ","),
		// No insecure default: fail closed at boot (Validate) if unset.
		PostgresDSN: os.Getenv("POSTGRES_DSN"),

		AdminEmail:   envOrDefault("ADMIN_EMAIL", "admin@zoikonex.com"),
		SMTPHost:     os.Getenv("SMTP_HOST"),
		SMTPPort:     envOrDefault("SMTP_PORT", "587"),
		SMTPUsername: os.Getenv("SMTP_USERNAME"),
		SMTPPassword: os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:     envOrDefault("SMTP_FROM", "no-reply@zoikonex.com"),
		SMTPUseTLS:   os.Getenv("SMTP_USE_TLS") == "true",
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Validate enforces fail-fast security invariants before the service accepts
// traffic. ALLOW_INSECURE_DB=true permits sslmode=disable for local dev only.
func (c Config) Validate() error {
	return configguard.ValidateDSN(c.PostgresDSN, os.Getenv("ALLOW_INSECURE_DB") == "true")
}
