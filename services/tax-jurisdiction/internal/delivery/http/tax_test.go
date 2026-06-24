package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/tax-jurisdiction/internal/delivery/http/mapper"
	"zoikonex/tax-jurisdiction/internal/domain/exemption"
	"zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	"zoikonex/tax-jurisdiction/internal/domain/taxdecision"
)

func TestTaxDenylist(t *testing.T) {
	// 1. Audit Tax Decision Redlining (Internal Engine Traces)
	d := &taxdecision.TaxDecision{
		ID:                  "dec_123",
		TenantID:            "forbidden_tenant",
		BrandID:             "forbidden_brand",
		ProviderRequestID:   "forbidden_req_id",
		ProviderRawResponse: map[string]any{"leak": "forbidden"},
		CorrelationID:       "forbidden_correlation",
		CausationID:         "forbidden_causation",
		TraceID:             "forbidden_trace",
		DecidedAt:           time.Now(),
	}

	decisionWire, _ := json.Marshal(mapper.MapToTaxDecisionResponse(d))

	// 2. Audit Exemption Redlining (Audit IDs)
	e := &exemption.Exemption{
		ID:            "exm_123",
		TenantID:      "forbidden_tenant",
		EvidenceID:    "forbidden_evidence",
		CorrelationID: "forbidden_correlation",
		ValidFrom:     time.Now(),
	}

	exemptionWire, _ := json.Marshal(mapper.MapToExemptionResponse(e))

	// 3. Audit Policy Redlining (Operational Metadata)
	p := &jurisdiction.JurisdictionPolicy{
		ID:            "pol_123",
		TenantID:      "forbidden_tenant",
		CorrelationID: "forbidden_correlation",
		EffectiveFrom: time.Now(),
	}

	policyWire, _ := json.Marshal(mapper.MapToPolicyResponse(p))

	// 4. Combine for Wire Scan
	auditWire := string(decisionWire) + string(exemptionWire) + string(policyWire)

	// 5. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"trace_id",
		"provider_request_id",
		"provider_raw_response",
		"evidence_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Tax Jurisdiction API wire: %s", field, auditWire)
		}
	}
}

func TestTaxErrorResponseDenylist(t *testing.T) {
	// D10 uses writeError which should only expose code/message/retryable
	recorder := httptest.NewRecorder()
	writeError(recorder, 500, "TEST_ERROR", "test_message", false)
	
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
