package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/evidence-ledger/internal/delivery/http/mapper"
	"zoikonex/evidence-ledger/internal/domain/evidence"
	"zoikonex/evidence-ledger/internal/usecase"
)

func TestEvidenceDenylist(t *testing.T) {
	// 1. Audit Evidence Redlining (Internal Security Metadata)
	rec := &evidence.Record{
		EvidenceID:    "ev_123",
		TenantID:      "forbidden_tenant",
		BrandID:       "forbidden_brand",
		CorrelationID: "forbidden_correlation",
		CausationID:   "forbidden_causation",
		SigningKeyID:  "forbidden_key_id",
		SourceSystem:  "forbidden_system",
		CreatedBy:     "forbidden_user",
		RecordedAt:    time.Now(),
		PayloadJSON:   []byte(`{"data":"test"}`),
	}

	evWire, _ := json.Marshal(mapper.MapToEvidenceResponse(rec))

	// 2. Audit Append Receipt Redlining
	appendOut := &usecase.AppendOutput{
		EvidenceID:    "ev_123",
		PayloadHash:   "abc",
		RecordedAt:    time.Now(),
	}
	appendWire, _ := json.Marshal(mapper.MapFromAppendOutput(appendOut))

	// 3. Audit Verify Receipt Redlining
	verifyOut := &usecase.VerifyOutput{
		EvidenceID:    "ev_123",
		Valid:         true,
		FailureReason: "forbidden_reason",
	}
	verifyWire, _ := json.Marshal(mapper.MapFromVerifyOutput(verifyOut))

	// 4. Combine for Wire Scan
	auditWire := string(evWire) + string(appendWire) + string(verifyWire)

	// 5. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"signing_key_id",
		"source_system",
		"created_by",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Evidence Ledger API wire: %s", field, auditWire)
		}
	}
}

func TestEvidenceErrorResponseDenylist(t *testing.T) {
	// D13 uses writeErrorFull which should only expose code/message/retryable
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	writeErrorFull(recorder, req, 500, "TEST_ERROR", "test_message", false)
	
	auditWire := recorder.Body.String()
	
	denylist := []string{
		"tenant_id",
		"brand_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION: internal key '%s' leaked in error response: %s", field, auditWire)
		}
	}
}
