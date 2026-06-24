package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/custmr-lfc-kyc/internal/delivery/http/mapper"
	"zoikonex/custmr-lfc-kyc/internal/domain/document"
	"zoikonex/custmr-lfc-kyc/internal/domain/kyc"
	"zoikonex/custmr-lfc-kyc/internal/domain/lifecycle"
)

func TestKYCDenylist(t *testing.T) {
	// 1. Mock the KYC Case
	c := &kyc.KYCCase{
		CaseID:          "case_123",
		TenantID:        "forbidden_tenant", // Redlined
		BrandID:         "forbidden_brand",  // Redlined
		CorrelationID:   "forbidden_correlation", // Redlined
		TraceID:         "forbidden_trace", // Redlined
		ComplianceNotes: "forbidden_notes", // Redlined
		CreatedAt:       time.Now(),
	}

	caseWire, _ := json.Marshal(mapper.MapToKYCCaseResponse(c))

	// 2. Mock the KYC Document
	d := &document.KYCDocument{
		DocumentID:    "doc_123",
		TenantID:      "forbidden_tenant", // Redlined
		CorrelationID: "forbidden_correlation", // Redlined
		StorageRef:    "forbidden_storage", // Redlined
		CreatedAt:     time.Now(),
	}

	docWire, _ := json.Marshal(mapper.MapToDocumentResponse(d))

	// 3. Mock the Lifecycle Event
	e := &lifecycle.LifecycleEvent{
		EventID:       "evt_123",
		TenantID:      "forbidden_tenant", // Redlined
		BrandID:       "forbidden_brand", // Redlined
		TraceID:       "forbidden_trace", // Redlined
		CorrelationID: "forbidden_correlation", // Redlined
		Metadata:      "forbidden_metadata", // Redlined
		OccurredAt:    time.Now(),
	}

	eventWire, _ := json.Marshal(mapper.MapToLifecycleEventResponse(e))

	// 4. Combine payload logic
	auditWire := string(caseWire) + string(docWire) + string(eventWire)

	// 5. ZN-ADR-018 Denylist Fields
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"trace_id",
		"storage_ref",
		"compliance_notes",
		"metadata",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public KYC API wire: %s", field, auditWire)
		}
	}
}

func TestKYCErrorResponseDenylist(t *testing.T) {
	// D5 uses respondError which should expose code/message
	recorder := httptest.NewRecorder()
	respondError(recorder, 500, "TEST_ERROR", "test_message")
	
	auditWire := recorder.Body.String()
	
	denylist := []string{
		"tenant_id",
		"brand_id",
		"correlation_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION: internal key '%s' leaked in error response: %s", field, auditWire)
		}
	}
}
