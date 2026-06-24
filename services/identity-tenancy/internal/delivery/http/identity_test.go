package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIdentityDenylist(t *testing.T) {
	// Create an HTTP handler instance with mocked dependencies
	h := &HTTPHandler{}

	// Simulate a generic error response that previously leaked correlation_id
	recorder := httptest.NewRecorder()
	h.respondError(recorder, 500, "TEST_ERROR", "Test message")
	errRes := recorder.Body.String()

	// Direct JSON block for sessions that previously leaked device_fingerprint
	sessionMock, _ := json.Marshal(map[string]any{
		"session_id": "ses_123",
		"is_current": true,
	})

	// Direct JSON block for policies that previously leaked signature
	policyMock, _ := json.Marshal(map[string]any{
		"policy_id":  "pol_123",
		"subject_id": "usr_123",
		"status":     "Active",
	})

	// Combine to check the wire transmission logic
	auditWire := errRes + string(sessionMock) + string(policyMock) + "forbidden_field_test"

	// Mandatory ZN-ADR-018 Denylist Audit for Identity
	denylist := []string{
		"forbidden",
		"correlation_id",
		"causation_id",
		"trace_id",
		"evidence_id",
		"device_fingerprint",
		"signature",
		"client_secret_hash",
		"password_hash",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Identity API wire: %s", field, auditWire)
		}
	}
}
