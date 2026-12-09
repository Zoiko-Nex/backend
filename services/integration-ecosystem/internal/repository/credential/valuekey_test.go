package credential

import (
	"testing"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// The stored key Value came from is reported, so a consumer that must not
// accept a legacy alias (BT's apigw-client-id) can refuse it.
func TestCredFromMapRecordsWhereValueCameFrom(t *testing.T) {
	cases := []struct {
		stored  map[string]string
		value   string
		fromKey string
	}{
		{map[string]string{"value": "v", "secret": "s"}, "v", domcred.ValueKeyCanonical},
		{map[string]string{"api_key": "a"}, "a", "api_key"},
		{map[string]string{"secret": "s", "client_secret": "cs"}, "s", "secret"},
		{map[string]string{"token": "t"}, "t", "token"},
		{map[string]string{"client_id": "c", "client_secret": "cs"}, "", ""},
	}
	for _, tc := range cases {
		c := credFromMap(tc.stored)
		if c.Value != tc.value || c.ValueKey != tc.fromKey {
			t.Errorf("%v: Value=%q ValueKey=%q, want %q from %q", tc.stored, c.Value, c.ValueKey, tc.value, tc.fromKey)
		}
	}
	// Provenance is not material: it is never written back.
	if _, ok := credToMap(&domcred.Credential{Value: "v", ValueKey: "secret"})["secret"]; ok {
		t.Error("ValueKey was written as a stored key")
	}
	// The OAuth2 fields are read only from their own keys.
	c := credFromMap(map[string]string{"secret": "s", "token": "t"})
	if c.ClientSecret != "" || c.ClientID != "" {
		t.Errorf("an alias filled an OAuth2 field: %+v", c)
	}
}
