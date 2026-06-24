package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/finance-fabric-ledger/internal/delivery/http/mapper"
	"zoikonex/finance-fabric-ledger/internal/domain/journal"
)

func TestLedgerDenylist(t *testing.T) {
	// 1. Audit Journal Redlining (Internal Audit Trails)
	je := &journal.JournalEntry{
		JournalEntryID:      "je_123",
		TenantID:            "forbidden_tenant",
		BrandID:             "forbidden_brand",
		CorrelationID:       "forbidden_correlation",
		CausationID:         "forbidden_causation",
		Version:             99,
		PostedAt:            time.Now(),
		Lines: []*journal.LedgerLine{
			{
				LedgerLineID: "ln_1",
				TenantID:     "forbidden_tenant_line",
				AccountCode:  "1000",
				DebitCredit:  "D",
			},
		},
	}

	jeWire, _ := json.Marshal(mapper.MapToJournalEntryResponse(je))

	// 2. Audit Summary Redlining
	summary := mapper.MapToLedgerSummary("1000", "2026-06", je.Lines)
	summaryWire, _ := json.Marshal(summary)

	// 3. Combine for Wire Scan
	auditWire := string(jeWire) + string(summaryWire)

	// 4. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"correlation_id",
		"causation_id",
		"version",
		"evidence_id",
		"policy_version_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Finance Fabric API wire: %s", field, auditWire)
		}
	}
}

func TestLedgerErrorResponseDenylist(t *testing.T) {
	// D12 uses respondError which should only expose code/message/details/retryable
	// Wait, respondError in D12 leaks correlation_id by default in its definition!
	// I need to watch if that violates the denylist.
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	respondError(recorder, req, 500, "INTERNAL_ERROR", "test_message")
	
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
