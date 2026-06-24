package mapper

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
)

func TestToNormalisedUsageResponse_AntiLeakage(t *testing.T) {
	// 1. Setup a "verbose" internal model with sensitive metadata
	internalRecord := &normalised.NormalisedRecord{
		ID:            "norm_123",
		TenantID:      "ten_secret_456",
		TraceID:       "trace_internal_789",
		SubscriberID:  "sub_001",
		UsageType:     "DATA",
		Quantity:      1024,
		QuantityUnit:  "BYTES",
		UsageStartAt:  time.Now(),
		Status:        "NORMALISED",
		CorrelationID: "corr_999",
	}

	// 2. Map to DTO
	dto := ToNormalisedUsageResponse(internalRecord)

	// 3. Serialise to JSON
	jsonBytes, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("Failed to serialise DTO: %v", err)
	}
	jsonStr := string(jsonBytes)

	// 4. Assert Anti-Leakage Boundary
	forbiddenFields := []string{
		"tenant_id",
		"trace_id",
		"correlation_id",
		"ten_secret",
		"trace_internal",
	}

	for _, field := range forbiddenFields {
		if strings.Contains(strings.ToLower(jsonStr), field) {
			t.Errorf("SECURITY BREACH: Internal field/value '%s' leaked into public JSON response: %s", field, jsonStr)
		}
	}

	// 5. Assert Lean Payload Structure
	if !strings.Contains(jsonStr, "subscriber_id") {
		t.Errorf("FAILED: Public field 'subscriber_id' missing from response: %s", jsonStr)
	}

	t.Logf("Validated Lean Payload: %s", jsonStr)
}
