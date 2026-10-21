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
