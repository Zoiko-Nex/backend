package config

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"zoikonex/integration-ecosystem/internal/usecase/invocation"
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

// CONNECTOR_MAX_ATTEMPTS above the ceiling refuses to start: the idempotency
// stale thresholds assume a call ends well within them. Unset or zero keeps
// meaning the default.
func TestConnectorMaxAttemptsIsCapped(t *testing.T) {
	t.Setenv("ALLOW_INSECURE_DB", "true")
	base := Config{PostgresDSN: "postgres://u@localhost:5432/db?sslmode=disable"}
	for _, ok := range []int{0, 1, MaxConnectorAttempts} {
		c := base
		c.ConnectorMaxAttempts = ok
		if err := c.Validate(); err != nil {
			t.Errorf("CONNECTOR_MAX_ATTEMPTS=%d refused: %v", ok, err)
		}
	}
	c := base
	c.ConnectorMaxAttempts = MaxConnectorAttempts + 1
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "CONNECTOR_MAX_ATTEMPTS") {
		t.Errorf("CONNECTOR_MAX_ATTEMPTS=%d accepted: %v", c.ConnectorMaxAttempts, err)
	}
	if MaxConnectorAttempts != invocation.MaxAttemptsCeiling {
		t.Errorf("config allows %d attempts but the gateway caps at %d", MaxConnectorAttempts, invocation.MaxAttemptsCeiling)
	}
}

// A stopping process waits long enough for the longest provider write to
// finish and be recorded, and the production container is given longer
// still, so Docker does not kill it mid-write.
func TestShutdownDrainOutlastsTheLongestWrite(t *testing.T) {
	const nexusLogin = 60 * time.Second // nexus.loginTimeout
	longestWrite := 2 * (invocation.MaxAttemptTimeout + nexusLogin)
	if ShutdownDrain < longestWrite+30*time.Second {
		t.Fatalf("drain %v is shorter than the longest write (%v) plus recording", ShutdownDrain, longestWrite)
	}
	if got := Load().GracefulShutdownTimeout; got != ShutdownDrain {
		t.Errorf("GracefulShutdownTimeout = %v, want %v", got, ShutdownDrain)
	}

	raw, err := os.ReadFile("../../../../deployments/docker-compose.production.yml")
	if err != nil {
		t.Skipf("production compose not available: %v", err)
	}
	compose := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(compose, "\n  integration-ecosystem:\n")
	if start < 0 {
		t.Fatal("integration-ecosystem service not found in the production compose")
	}
	block := compose[start+1:]
	if end := regexp.MustCompile(`\n  [a-z][a-z0-9-]*:\n`).FindStringIndex(block); end != nil {
		block = block[:end[0]]
	}
	m := regexp.MustCompile(`(?m)^    stop_grace_period: (\S+)`).FindStringSubmatch(block)
	if m == nil {
		t.Fatal("integration-ecosystem sets no stop_grace_period of its own")
	}
	grace, err := time.ParseDuration(m[1])
	if err != nil {
		t.Fatalf("stop_grace_period %q: %v", m[1], err)
	}
	if grace <= ShutdownDrain {
		t.Errorf("stop_grace_period %v must exceed the drain %v", grace, ShutdownDrain)
	}
}
