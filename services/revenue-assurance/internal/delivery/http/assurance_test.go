package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/revenue-assurance/internal/delivery/http/mapper"
	"zoikonex/revenue-assurance/internal/domain/leakage"
	"zoikonex/revenue-assurance/internal/domain/reconciliation"
	"zoikonex/revenue-assurance/internal/domain/rule"
)

func TestAssuranceDenylist(t *testing.T) {
	// 1. Audit Reconciliation Run Redlining (Internal Logic)
	run := &reconciliation.ReconciliationRun{
		ID:            "run_123",
		TenantID:      "forbidden_tenant",
		BrandID:       "forbidden_brand",
		CorrelationID: "forbidden_correlation",
		CausationID:   "forbidden_causation",
		TraceID:       "forbidden_trace",
		EvidenceID:    "forbidden_evidence",
		SummaryNotes:  "forbidden_notes",
		StartedAt:     time.Now(),
	}

	runWire, _ := json.Marshal(mapper.MapToReconciliationResponse(run))

	// 2. Audit Leakage Case Redlining (Audit Trails)
	lc := &leakage.LeakageCase{
		ID:            "case_123",
		TenantID:      "forbidden_tenant",
		CorrelationID: "forbidden_correlation",
		SourceSystem:  "forbidden_system",
		DetectedAt:    time.Now(),
	}

	caseWire, _ := json.Marshal(mapper.MapToLeakageResponse(lc))

	// 3. Audit Assurance Rule Redlining (Config Orchestration)
	asr := &rule.AssuranceRule{
		ID:            "rule_123",
		TenantID:      "forbidden_tenant",
		CorrelationID: "forbidden_correlation",
		CreatedAt:     time.Now(),
	}

	ruleWire, _ := json.Marshal(mapper.MapToRuleResponse(asr))

	// 4. Combine for Wire Scan
	auditWire := string(runWire) + string(caseWire) + string(ruleWire)

	// 5. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"trace_id",
		"evidence_id",
		"source_system",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Revenue Assurance API wire: %s", field, auditWire)
		}
	}
}

func TestAssuranceErrorResponseDenylist(t *testing.T) {
	// D14 uses writeError which should only expose code/message/retryable
	recorder := httptest.NewRecorder()
	writeError(recorder, 500, "TEST_ERROR", "test_message", false)
	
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
