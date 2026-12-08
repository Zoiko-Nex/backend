package http

import (
	"strings"
	"testing"
)

func TestConnectionValidationMatchesTheTable(t *testing.T) {
	const connector = "8f14e45f-ceea-467a-9575-3b8f1a7c2d10"
	if p := validateConnection(connector, "SANDBOX", "DEDICATED_TENANT", "", "conn"); p != "" {
		t.Fatalf("valid connection refused: %s", p)
	}
	cases := []struct{ connector, env, mode, status, want string }{
		{"x", "SANDBOX", "DEDICATED_TENANT", "", "connector_id"},
		{connector, "STAGING", "DEDICATED_TENANT", "", "environment"},
		// What the dashboard used to send: traffic direction, not tenancy.
		{connector, "SANDBOX", "OUTBOUND", "", "connection_mode"},
		{connector, "SANDBOX", "BIDIRECTIONAL", "", "connection_mode"},
		{connector, "SANDBOX", "SHARED_PARTNER_MULTI_TENANT", "LIVE", "status"},
	}
	for _, c := range cases {
		if p := validateConnection(c.connector, c.env, c.mode, c.status, "conn"); !strings.Contains(p, c.want) {
			t.Errorf("%+v: got %q, want it to name %s", c, p, c.want)
		}
	}
}
