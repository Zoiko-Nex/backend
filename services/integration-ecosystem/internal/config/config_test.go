package config

import (
	"strings"
	"testing"
)

// A trusted proxy range decides whose X-Forwarded-For the callback allowlist
// believes. A catch-all range would believe anyone's.
func TestTrustedProxyRangeCannotBeEveryAddress(t *testing.T) {
	t.Setenv("ALLOW_INSECURE_DB", "true")
	base := Config{PostgresDSN: "postgres://u@localhost:5432/db?sslmode=disable"}
	if err := base.Validate(); err != nil {
		t.Fatalf("baseline config refused: %v", err)
	}
	for _, cidr := range []string{"0.0.0.0/0", "::/0", " 0.0.0.0/0 "} {
		c := base
		c.CallbackTrustedProxyCIDRs = []string{"10.0.0.0/8", cidr}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "trusts every address") {
			t.Errorf("%q accepted as a trusted proxy range: %v", cidr, err)
		}
	}
	c := base
	c.CallbackTrustedProxyCIDRs = []string{"10.0.0.0/8"}
	if err := c.Validate(); err != nil {
		t.Fatalf("a proxy subnet refused: %v", err)
	}
}

// Dev-only escape hatches must not start in production, and an unset APP_ENV
// counts as production.
func TestDevEscapeHatchesRefusedInProduction(t *testing.T) {
	t.Setenv("ALLOW_INSECURE_DB", "true")
	base := Config{PostgresDSN: "postgres://u@localhost:5432/db?sslmode=disable"}
	hatches := map[string]func(*Config){
		"WEBHOOK_ALLOW_INSECURE_CALLBACKS": func(c *Config) { c.WebhookAllowInsecure = true },
		"ALLOW_DEV_CREDENTIALS":            func(c *Config) { c.AllowDevCredentials = true },
		"EGRESS_ALLOW_PRIVATE_ADDRESSES":   func(c *Config) { c.EgressAllowPrivate = true },
	}
	for _, env := range []string{"production", ""} {
		t.Setenv("APP_ENV", env)
		for name, set := range hatches {
			c := base
			set(&c)
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("APP_ENV=%q: %s accepted: %v", env, name, err)
			}
		}
		t.Setenv("ALLOW_DEV_JWT", "true")
		if err := base.Validate(); err == nil || !strings.Contains(err.Error(), "ALLOW_DEV_JWT") {
			t.Errorf("APP_ENV=%q: ALLOW_DEV_JWT accepted: %v", env, err)
		}
		t.Setenv("ALLOW_DEV_JWT", "")
	}

	// Allowed in an explicit development environment.
	t.Setenv("APP_ENV", "development")
	t.Setenv("ALLOW_DEV_JWT", "true")
	for name, set := range hatches {
		c := base
		set(&c)
		if err := c.Validate(); err != nil {
			t.Errorf("development: %s refused: %v", name, err)
		}
	}
}
