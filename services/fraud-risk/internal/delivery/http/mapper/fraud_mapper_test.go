package mapper

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/fraud-risk/internal/domain/fraudcase"
	"zoikonex/fraud-risk/internal/domain/fraudrule"
	"zoikonex/fraud-risk/internal/domain/risksignal"
)

func TestFraudDenylist(t *testing.T) {
	// 1. Create domain objects with "poisoned" internal metadata.
	fc := &fraudcase.FraudCase{
		ID:            "fc_123",
		TenantID:      "tenant_poison",
		BrandID:       "brand_poison",
		CorrelationID: "forbidden_correlation",
		CausationID:   "forbidden_causation",
		TraceID:       "forbidden_trace",
		EvidenceID:    "forbidden_evidence",
		RiskScore:     99,
		Status:        "OPEN",
		CreatedAt:     time.Now(),
	}

	signal := &risksignal.RiskSignal{
		ID:          "sig_123",
		SignalScore: 88,
		RawSignal:   "{\"secret\":\"logic\"}",
		EvidenceID:  "forbidden_sig_evidence",
		DetectedAt:  time.Now(),
	}

	rule := &fraudrule.FraudRule{
		ID:         "rule_123",
		Name:       "VelocityCheck",
		ConfigJSON: "{\"max_count\": 5}",
		Status:     "ACTIVE",
	}

	// 2. Map to public DTOs.
	dtoCase := MapToFraudCaseResponse(fc)
	dtoSignal := MapToRiskSignalResponse(signal)
	dtoRule := MapToFraudRuleResponse(rule)

	// 3. Marshal to JSON (Simulating the wire).
	jsonCase, _ := json.Marshal(dtoCase)
	jsonSignal, _ := json.Marshal(dtoSignal)
	jsonRule, _ := json.Marshal(dtoRule)

	// 4. Combined audit string.
	auditWire := string(jsonCase) + string(jsonSignal) + string(jsonRule)

	// 5. Mandatory ZN-ADR-018 Denylist Audit.
	denylist := []string{
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"trace_id",
		"evidence_id",
		"risk_score",
		"signal_score",
		"raw_signal",
		"config_json",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Fraud API wire: %s", field, auditWire)
		}
	}
}
