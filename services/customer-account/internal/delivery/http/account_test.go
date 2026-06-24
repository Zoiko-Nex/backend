package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCustomerAccountDenylist(t *testing.T) {
	// 1. Mock the Handler
	h := &HTTPHandler{}

	// 2. Simulate generic error response (previously leaked correlation_id)
	recorder := httptest.NewRecorder()
	h.respondError(recorder, 500, "TEST_ERROR", "Test message")
	errRes := recorder.Body.String()

	// 3. Simulate Party structure that previously leaked tenant_id/brand_id
	partyMock, _ := json.Marshal(map[string]any{
		"party_id":   "party_123",
		"party_type": "INDIVIDUAL",
	})

	// 4. Simulate poisoned baseResponse 
	baseResp := baseResponse{
		ID:            "acc_123",
		TenantID:      "forbidden_tenant",
		BrandID:       "forbidden_brand",
		CorrelationID: "forbidden_correlation",
		CausationID:   "forbidden_causation",
		TraceID:       "forbidden_trace",
		EvidenceID:    "forbidden_evidence",
		Status:        "ACTIVE",
		CreatedAt:     time.Now(),
	}

	accResp := accountResponse{
		baseResponse: baseResp,
		CustomerID:   "cust_123",
	}
	accWire, _ := json.Marshal(accResp)

	// 5. Aggregate logic for wire transmission scan
	auditWire := errRes + string(partyMock) + string(accWire)

	// 6. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"trace_id",
		"evidence_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Customer Account API wire: %s", field, auditWire)
		}
	}
}
