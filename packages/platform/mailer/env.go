package mailer

import (
	"os"
	"strconv"
	"strings"
)

// ConfigFromEnv reads SMTP_HOST, SMTP_PORT (default 465), SMTP_USERNAME,
// SMTP_PASSWORD, SMTP_FROM_ADDRESS, SMTP_FROM_NAME and SMTP_USE_TLS (default
// true). ok is false unless SMTP_HOST and SMTP_FROM_ADDRESS are both set: the
// sender is never defaulted.
func ConfigFromEnv() (cfg Config, ok bool) {
	cfg = Config{
		Host:        strings.TrimSpace(os.Getenv("SMTP_HOST")),
		Port:        strings.TrimSpace(os.Getenv("SMTP_PORT")),
		Username:    os.Getenv("SMTP_USERNAME"),
		Password:    os.Getenv("SMTP_PASSWORD"),
		FromAddress: strings.TrimSpace(os.Getenv("SMTP_FROM_ADDRESS")),
		FromName:    strings.TrimSpace(os.Getenv("SMTP_FROM_NAME")),
		UseTLS:      true,
	}
	if cfg.Port == "" {
		cfg.Port = "465"
	}
	if v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv("SMTP_USE_TLS"))); err == nil {
		cfg.UseTLS = v
	}
	return cfg, cfg.Host != "" && cfg.FromAddress != ""
}
