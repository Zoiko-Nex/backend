package reconciliation

import (
	"testing"
	"time"
)

func TestEvaluateRun(t *testing.T) {
	profile := &ReconciliationProfile{
		ProfileID:          "rec-001",
		TenantID:           "ten-001",
		DomainName:         "Payments",
		PartnerName:        "Stripe",
		ReconciliationType: "THREE_WAY",
		ToleranceAmount:    0.05,
		Currency:           "USD",
		IsActive:           true,
	}

	run := &ReconciliationRun{
		RunID:       "run-001",
		ProfileID:   profile.ProfileID,
		TenantID:    profile.TenantID,
		PeriodStart: time.Now().Add(-24 * time.Hour),
		PeriodEnd:   time.Now(),
		Status:      StatusRunning,
	}

	records := []RecordCompare{
		{ReferenceID: "ref-1", ZoikoAmount: 100.00, ProviderAmount: 100.00, LedgerAmount: 100.00},
		{ReferenceID: "ref-2", ZoikoAmount: 50.00, ProviderAmount: 50.02, LedgerAmount: 50.01},    // within 0.05 tolerance
		{ReferenceID: "ref-3", ZoikoAmount: 200.00, ProviderAmount: 180.00, LedgerAmount: 200.00}, // discrepancy $20
	}

	EvaluateRun(run, profile, records)

	if run.TotalRecords != 3 {
		t.Errorf("TotalRecords = %d, want 3", run.TotalRecords)
	}

	if run.MatchedRecords != 2 {
		t.Errorf("MatchedRecords = %d, want 2", run.MatchedRecords)
	}

	if run.DiscrepancyRecords != 1 {
		t.Errorf("DiscrepancyRecords = %d, want 1", run.DiscrepancyRecords)
	}

	if run.Status != StatusDiscrepancyFound {
		t.Errorf("Status = %s, want %s", run.Status, StatusDiscrepancyFound)
	}
}
