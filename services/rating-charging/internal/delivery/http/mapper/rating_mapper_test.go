package mapper

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zoiko/zoikonex/services/rating-charging/internal/domain/rating"
)

func TestToOCSReservationResponse_AntiLeakage(t *testing.T) {
	// 1. Setup internal model with full metadata
	internal := &rating.OCSReservation{
		ReservationID:    "res_123",
		TenantID:         "ten_abc",
		SubscriberID:     "sub_001",
		Status:           "RESERVED",
		ReservedMinorUnits: 500,
		CurrencyCode:     "USD",
		CausationID:      "caus-secret-456", // Forbidden in DTO
		TraceID:          "trace-secret-789", // Forbidden in DTO
		SourceSystem:     "ZN-OCS-01-INTERNAL", // Forbidden in DTO
	}

	// 2. Map to DTO
	dto := ToOCSReservationResponse(internal, "trace-public-abc")

	// 3. Serialise to JSON
	jsonBytes, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("Failed to serialise DTO: %v", err)
	}
	jsonStr := string(jsonBytes)

	// 4. Assert Anti-Leakage Boundary
	forbiddenValues := []string{
		"caus-secret",
		"trace-secret",
		"INTERNAL",
		"ten_abc",
	}

	for _, val := range forbiddenValues {
		if strings.Contains(jsonStr, val) {
			t.Errorf("SECURITY BREACH: Internal value '%s' leaked into public JSON: %s", val, jsonStr)
		}
	}

	// 5. Assert Public Fields present
	if !strings.Contains(jsonStr, "reserved_units") {
		t.Errorf("FAILED: Public field 'reserved_units' missing: %s", jsonStr)
	}

	t.Logf("Validated Rating-Lean Payload: %s", jsonStr)
}
