package mailer

import "testing"

func TestConfigFromEnvNeedsHostAndSender(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_FROM_ADDRESS", "")
	if _, ok := ConfigFromEnv(); ok {
		t.Fatal("no sender address must not be ok")
	}
	t.Setenv("SMTP_FROM_ADDRESS", "alerts@example.com")
	t.Setenv("SMTP_USE_TLS", "false")
	cfg, ok := ConfigFromEnv()
	if !ok || cfg.Port != "465" || cfg.UseTLS {
		t.Fatalf("cfg %+v ok %v", cfg, ok)
	}
}
