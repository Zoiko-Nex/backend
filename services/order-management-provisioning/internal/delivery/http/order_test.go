package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/order-management-provisioning/internal/delivery/http/mapper"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/sim"
)

func TestOrderDenylist(t *testing.T) {
	// 1. Audit Order Redlining (Saga Telemetry)
	o := &order.Order{
		OrderID:       "ord_123",
		TenantID:      "forbidden_tenant",
		BrandID:       "forbidden_brand",
		CorrelationID: "forbidden_correlation",
		WorkflowID:    "forbidden_workflow",
		TraceID:       "forbidden_trace",
		CreatedAt:     time.Now(),
	}

	orderWire, _ := json.Marshal(mapper.MapToOrderResponse(o))

	// 2. Audit SIM Redlining (Network Secrets)
	s := &sim.SIMRecord{
		SIMID:         "sim_123",
		TenantID:      "forbidden_tenant",
		CausationID:   "forbidden_causation",
		CorrelationID: "forbidden_correlation",
		CreatedAt:     time.Now(),
	}

	simWire, _ := json.Marshal(mapper.MapToSIMResponse(s))

	// 3. Aggregate for Wire Scan
	auditWire := string(orderWire) + string(simWire)

	// 4. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"workflow_id",
		"causation_id",
		"trace_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Order Management API wire: %s", field, auditWire)
		}
	}
}

func TestErrorResponseDenylist(t *testing.T) {
	// D4 uses respondError which should only expose code/message
	recorder := httptest.NewRecorder()
	// We use "forbidden" in the message just to test, but we verify it's NOT a key
	respondError(recorder, nil, 500, "TEST_ERROR", "test_message")
	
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
