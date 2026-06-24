package http

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/dunning-collections-disputes/internal/delivery/http/mapper"
	"zoikonex/dunning-collections-disputes/internal/domain/dispute"
	"zoikonex/dunning-collections-disputes/internal/domain/dunningcase"
)

func TestDunningDenylist(t *testing.T) {
	// 1. Audit Dunning Case Redlining (Recovery Orchestration)
	now := time.Now()
	dc := &dunningcase.DunningCase{
		ID:                  "dc_123",
		TenantID:            "forbidden_tenant",
		BrandID:             "forbidden_brand",
		DataResidencyRegion: "forbidden_region",
		NextActionDueAt:     &now,
		WriteOffJournalID:   "forbidden_journal",
		CorrelationID:       "forbidden_correlation",
		CausationID:         "forbidden_causation",
		CreatedBy:           "forbidden_user",
		UpdatedBy:           "forbidden_user",
		Status:              "PENDING",
	}

	caseWire, _ := json.Marshal(mapper.MapToDunningCaseResponse(dc))

	// 2. Audit Dispute Redlining (Investigation Metadata)
	d := &dispute.Dispute{
		ID:                  "disp_123",
		TenantID:            "forbidden_tenant",
		AssignedTo:          "forbidden_staff",
		CreditNoteRef:       "forbidden_credit_ref",
		ResolutionNotes:     "forbidden_internal_notes",
		Status:              "OPEN",
	}

	// We redline ResolutionNotes to prevent staff notes leakage
	disputeWire, _ := json.Marshal(mapper.MapToDisputeResponse(d))

	// 3. Combine for Wire Scan
	auditWire := string(caseWire) + string(disputeWire)

	// 4. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"data_residency_region",
		"next_action_due_at",
		"write_off_journal_id",
		"correlation_id",
		"causation_id",
		"created_by",
		"updated_by",
		"assigned_to",
		"credit_note_ref",
		"resolution_notes",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Dunning API wire: %s", field, auditWire)
		}
	}
}
