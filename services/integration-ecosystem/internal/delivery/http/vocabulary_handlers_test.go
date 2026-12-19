package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// The console must be offered FIXED_BROADBAND (issue #67) alongside the mobile
// MVNE_PLATFORM type, and nothing the API refuses.
func TestConnectorVocabularyOffersFixedBroadband(t *testing.T) {
	rec := httptest.NewRecorder()
	(&HTTPHandler{}).GetConnectorVocabulary(rec, httptest.NewRequest(http.MethodGet, "/v1/connector-vocabulary", nil))
	var v map[string][]string
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	offered := map[string]bool{}
	for _, ct := range v["connector_types"] {
		offered[ct] = true
	}
	for _, want := range []string{"FIXED_BROADBAND", "MVNE_PLATFORM", "MFT_SFTP"} {
		if !offered[want] {
			t.Errorf("connector_types %v does not offer %s", v["connector_types"], want)
		}
	}
	if offered["TRANSATEL"] || offered["BT_WHOLESALE"] {
		t.Error("a provider name is offered as a connector type")
	}
	if len(v["auth_types"]) != 6 {
		t.Errorf("auth_types = %v, want the six recorded mechanisms (SSH_PASSWORD since 000036)", v["auth_types"])
	}
}

// The console builds its option lists from this endpoint, so every value it
// serves must be one the API accepts, and every list must be there.
func TestConnectorVocabularyOffersOnlyAcceptedValues(t *testing.T) {
	rec := httptest.NewRecorder()
	(&HTTPHandler{}).GetConnectorVocabulary(rec, httptest.NewRequest(http.MethodGet, "/v1/connector-vocabulary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var v map[string][]string
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"connector_types", "auth_types", "tenancy_modes", "credential_scopes",
		"revenue_presentations", "merchant_or_payee_roles", "data_processing_roles", "uat_modes",
		"approval_roles", "environments", "subscriber_identifier_types"} {
		if len(v[key]) == 0 {
			t.Errorf("%s missing or empty", key)
		}
	}

	hasher, err := guardrail.NewHasher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range v["subscriber_identifier_types"] {
		if _, err := hasher.Key(guardrail.SubscriberRef{Type: guardrail.IdentifierType(it), Value: "8901240180000000001"}); err != nil {
			t.Errorf("subscriber_identifier_type %s offered but refused: %v", it, err)
		}
	}

	register := func(connType, authType string) error {
		_, err := (&connector.Connector{}).Register("c", "t", "b", "", "n", connType, "p", authType, "vault/p")
		return err
	}
	for _, ct := range v["connector_types"] {
		if err := register(ct, "API_KEY"); err != nil {
			t.Errorf("connector_type %s offered but refused: %v", ct, err)
		}
	}
	for _, at := range v["auth_types"] {
		if err := register("CRM", at); err != nil {
			t.Errorf("auth_type %s offered but refused: %v", at, err)
		}
	}
	topology := func(field int, value string) error {
		args := make([]string, 9)
		args[field] = value
		return (&connector.Connector{ConnectorType: "CRM"}).ApplyTopology(args[0], args[1], args[2], args[3],
			args[4], args[5], args[6], args[7], args[8])
	}
	for key, field := range map[string]int{"tenancy_modes": 0, "credential_scopes": 2, "merchant_or_payee_roles": 4,
		"data_processing_roles": 6, "revenue_presentations": 7} {
		for _, value := range v[key] {
			if err := topology(field, value); err != nil {
				t.Errorf("%s %s offered but refused: %v", key, value, err)
			}
		}
	}
	for _, m := range v["uat_modes"] {
		if !guardrail.ValidUATMode(m) {
			t.Errorf("uat_mode %s offered but refused", m)
		}
	}
	for _, r := range v["approval_roles"] {
		if err := onboarding.ValidateApprovalRole(r); err != nil {
			t.Errorf("approval_role %s offered but refused: %v", r, err)
		}
	}
	for _, e := range v["environments"] {
		if _, err := onboarding.ValidateEnvironment(e); err != nil {
			t.Errorf("environment %s offered but refused: %v", e, err)
		}
	}
}
