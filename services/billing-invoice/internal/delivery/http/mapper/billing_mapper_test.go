package mapper

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
)

// TestInvoicingDTO_ForbiddenFieldsAbsent implements the JSON denylist pattern
// to verify that sensitive Class A data NEVER leaks to the API surface.
func TestInvoicingDTO_ForbiddenFieldsAbsent(t *testing.T) {
	now := time.Now().UTC()
	
	// 1. Setup fully populated domain Invoice with sensitive Class A data
	invoice := &billing.Invoice{
		InvoiceID:            "inv-123",
		TenantID:             "tenant-888",
		BrandID:              "brand-999",
		AccountID:            "acc-456",
		InvoiceNumber:        "INV-2026-001",
		Status:               billing.StatusIssued,
		SubtotalMinorUnits:   1000,
		TaxAmountMinorUnits:  200,
		TotalMinorUnits:      1200,
		CurrencyCode:         "USD",
		TaxDecisionID:        "tax-dec-777", // FORBIDDEN
		LedgerEntryID:        "ledger-555",  // FORBIDDEN
		EvidenceID:           "evid-444",    // FORBIDDEN
		WorkflowID:           "wf-333",      // FORBIDDEN
		ApprovalID:           "app-222",     // FORBIDDEN
		CausationID:          "caus-111",    // FORBIDDEN
		TraceID:              "trace-000",   // FORBIDDEN
		Version:              5,             // FORBIDDEN
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	// 2. Map and marshal to JSON
	dto := ToInvoiceResponse(invoice)
	b, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}

	// 3. Assert forbidden fields are ABSENT from the wire format
	forbidden := []string{
		"tenant_id",
		"brand_id",
		"tax_decision_id",
		"ledger_entry_id",
		"evidence_id",
		"workflow_id",
		"approval_id",
		"causation_id",
		"trace_id",
		"version",
		"created_at",
		"updated_at",
	}

	for _, field := range forbidden {
		if _, exists := raw[field]; exists {
			t.Errorf("SECURITY LEAK: Internal field %q found in public invoice JSON", field)
		}
	}
}

// TestCorrectionNotesDTO_ForbiddenFieldsAbsent verifies that internal 
// escalation and audit data are redlined from credit/debit notes.
func TestCorrectionNotesDTO_ForbiddenFieldsAbsent(t *testing.T) {
	// 1. Setup fully populated domain CreditNote
	cn := &billing.CreditNote{
		CreditNoteID:         "cn-123",
		TenantID:             "tenant-888",
		BrandID:              "brand-999",
		InvoiceID:            "inv-123",
		CreditNoteNumber:     "CN-2026-001",
		Status:               billing.NoteIssued,
		TotalCreditMinorUnits: 500,
		CurrencyCode:         "USD",
		EvidenceID:           "evid-444",    // FORBIDDEN
		Version:              2,             // FORBIDDEN
		IssuedAt:             time.Now().UTC(),
	}

	// 2. Map and marshal to JSON
	dto := ToCreditNoteResponse(cn)
	b, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}

	// 3. Assert forbidden fields are ABSENT
	forbidden := []string{
		"tenant_id",
		"brand_id",
		"evidence_id",
		"version",
	}

	for _, field := range forbidden {
		if _, exists := raw[field]; exists {
			t.Errorf("SECURITY LEAK: Internal field %q found in public credit note JSON", field)
		}
	}
}
