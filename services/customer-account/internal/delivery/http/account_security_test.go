package http

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/customer-account/internal/delivery/http/mapper"
	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/party"
)

func TestAccountDenylist(t *testing.T) {
	// 1. Audit Party Redlining (Baseline)
	p := &party.Party{
		PartyID:             "p_123",
		TenantID:            "forbidden_tenant",
		BrandID:             "forbidden_brand",
		DataResidencyRegion: "forbidden_region",
		CorrelationID:       "forbidden_correlation",
		CreatedAt:           time.Now(),
	}

	partyWire, _ := json.Marshal(mapper.MapToPartyResponse(p))

	// 2. Audit Customer Redlining (Privacy & Lifecycle)
	c := &customer.Customer{
		CustomerID:      "c_123",
		TenantID:        "forbidden_tenant",
		PIIErasureKeyID: "forbidden_erasure",
		CausationID:     "forbidden_causation",
		TraceID:         "forbidden_trace",
		CreatedAt:       time.Now(),
	}

	customerWire, _ := json.Marshal(mapper.MapToCustomerResponse(c))

	// 3. Audit Account Redlining (Financial Orchestration)
	a := &account.Account{
		AccountID:       "a_123",
		TenantID:        "forbidden_tenant",
		SourceSystem:    "forbidden_source",
		EvidenceID:      "forbidden_evidence",
		CorrelationID:   "forbidden_correlation",
		CreatedAt:       time.Now(),
	}

	accountWire, _ := json.Marshal(mapper.MapToAccountResponse(a))

	// 4. Combine for Wire Scan
	auditWire := string(partyWire) + string(customerWire) + string(accountWire)

	// 5. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"data_residency_region",
		"correlation_id",
		"causation_id",
		"trace_id",
		"evidence_id",
		"source_system",
		"pii_erasure_key_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Account API wire: %s", field, auditWire)
		}
	}
}
