package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/partner-settlement/internal/delivery/http/mapper"
	"zoikonex/partner-settlement/internal/domain/costline"
	"zoikonex/partner-settlement/internal/domain/dispute"
	"zoikonex/partner-settlement/internal/domain/settlementrun"
)

func TestSettlementDenylist(t *testing.T) {
	// 1. Audit Cost Line Redlining (Orchestration Telemetry)
	cl := &costline.PartnerCostLine{
		ID:            "cl_123",
		TenantID:      "forbidden_tenant",
		BrandID:       "forbidden_brand",
		CorrelationID: "forbidden_correlation",
		CausationID:   "forbidden_causation",
		TraceID:       "forbidden_trace",
		RecordedAt:    time.Now(),
	}

	clWire, _ := json.Marshal(mapper.MapToCostLineResponse(cl))

	// 2. Audit Settlement Run Redlining (FX Traces)
	sr := &settlementrun.SettlementRun{
		ID:             "run_123",
		TenantID:       "forbidden_tenant",
		FxRateID:       "forbidden_fx_id",
		FxRateSnapshot: "forbidden_snapshot",
		CreatedAt:      time.Now(),
	}

	runWire, _ := json.Marshal(mapper.MapToSettlementRunResponse(sr))

	// 3. Audit Dispute Redlining (Internal Audit Trails)
	sd := &dispute.SettlementDispute{
		ID:            "dsp_123",
		TenantID:      "forbidden_tenant",
		CorrelationID: "forbidden_correlation",
		OpenedAt:      time.Now(),
	}

	disputeWire, _ := json.Marshal(mapper.MapToDisputeResponse(sd))

	// 4. Combine for Wire Scan
	auditWire := string(clWire) + string(runWire) + string(disputeWire)

	// 5. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"trace_id",
		"fx_rate_id",
		"fx_rate_snapshot",
		"evidence_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Partner Settlement API wire: %s", field, auditWire)
		}
	}
}

func TestSettlementErrorResponseDenylist(t *testing.T) {
	// D11 uses writeError which should only expose code/message/retryable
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
