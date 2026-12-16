package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetProviderCatalog(t *testing.T) {
	rec := httptest.NewRecorder()
	(&HTTPHandler{}).GetProviderCatalog(rec, httptest.NewRequest(http.MethodGet, "/v1/providers/catalog", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var body struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	names := map[string]map[string]any{}
	for _, p := range body.Providers {
		names[p["provider_name"].(string)] = p
	}
	if names["nexus"]["login_url"] != "https://api.nexus.mvnoc.ai/auth/login" ||
		names["transatel"]["token_url"] != "https://api.transatel.com/authentication/api/token" ||
		names["transatel"]["auth_type"] != "OAUTH2_CLIENT_CREDENTIALS" {
		t.Fatalf("catalogue = %s", rec.Body.String())
	}
}
