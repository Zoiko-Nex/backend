package settlementrun

import (
	"errors"
	"testing"
	"time"
)

func TestSettlementRun_Create(t *testing.T) {
	periodStart := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)

	t.Run("creates a valid run in OPEN status", func(t *testing.T) {
		sr := &SettlementRun{}
		event, err := sr.Create("run_1", "tn_1", "brand_1", "partner_1", "Partner One", "USD", "USD", "pv_1", periodStart, periodEnd, "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sr.Status != StatusOpen {
			t.Errorf("expected status %s, got %s", StatusOpen, sr.Status)
		}
		if sr.Version != 1 {
			t.Errorf("expected version 1, got %d", sr.Version)
		}
		if event.EventType != "SettlementRunCreated" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		sr := &SettlementRun{}
		_, err := sr.Create("run_1", "", "brand_1", "partner_1", "Partner One", "USD", "USD", "pv_1", periodStart, periodEnd, "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing partner ID", func(t *testing.T) {
		sr := &SettlementRun{}
		_, err := sr.Create("run_1", "tn_1", "brand_1", "", "Partner One", "USD", "USD", "pv_1", periodStart, periodEnd, "user_1")
		if !errors.Is(err, ErrMissingPartnerID) {
			t.Fatalf("expected ErrMissingPartnerID, got %v", err)
		}
	})

	t.Run("rejects period_start after period_end", func(t *testing.T) {
		sr := &SettlementRun{}
		_, err := sr.Create("run_1", "tn_1", "brand_1", "partner_1", "Partner One", "USD", "USD", "pv_1", periodEnd, periodStart, "user_1")
		if !errors.Is(err, ErrInvalidPeriod) {
			t.Fatalf("expected ErrInvalidPeriod, got %v", err)
		}
	})
}

func TestSettlementRun_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(sr *SettlementRun) (*RunEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"close from open", StatusOpen, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Close(10000, 2000, 8000, 5, "fx_1", "provider", "snap", "u")
		}, StatusClosed, false},
		{"close from closed fails", StatusClosed, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Close(10000, 2000, 8000, 5, "fx_1", "provider", "snap", "u")
		}, "", true},
		{"generate statement from closed", StatusClosed, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.GenerateStatement("stmt_1", "u")
		}, StatusStatementGenerated, false},
		{"generate statement from open fails", StatusOpen, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.GenerateStatement("stmt_1", "u")
		}, "", true},
		{"approve from statement generated", StatusStatementGenerated, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Approve("approver_1", "u")
		}, StatusApproved, false},
		{"approve from disputed", StatusDisputed, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Approve("approver_1", "u")
		}, StatusApproved, false},
		{"approve from open fails", StatusOpen, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Approve("approver_1", "u")
		}, "", true},
		{"initiate payment from approved", StatusApproved, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.InitiatePayment("u")
		}, StatusPaymentInitiated, false},
		{"initiate payment from open fails", StatusOpen, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.InitiatePayment("u")
		}, "", true},
		{"settle from payment initiated", StatusPaymentInitiated, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Settle("u")
		}, StatusSettled, false},
		{"settle from approved fails", StatusApproved, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Settle("u")
		}, "", true},
		{"dispute from closed", StatusClosed, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Dispute("amount mismatch", "u")
		}, StatusDisputed, false},
		{"dispute from statement generated", StatusStatementGenerated, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Dispute("amount mismatch", "u")
		}, StatusDisputed, false},
		{"dispute from approved", StatusApproved, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Dispute("amount mismatch", "u")
		}, StatusDisputed, false},
		{"dispute from open fails", StatusOpen, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Dispute("amount mismatch", "u")
		}, "", true},
		{"dispute from settled fails", StatusSettled, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Dispute("amount mismatch", "u")
		}, "", true},
		{"mark adjustment pending from settled", StatusSettled, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.MarkAdjustmentPending("u")
		}, StatusAdjustmentPending, false},
		{"mark adjustment pending from open fails", StatusOpen, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.MarkAdjustmentPending("u")
		}, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sr := &SettlementRun{Status: tt.from, Version: 1}
			event, err := tt.action(sr)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidRunState) {
					t.Errorf("expected ErrInvalidRunState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if sr.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, sr.Status)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestSettlementRun_DeletedGuard(t *testing.T) {
	now := time.Now().UTC()
	deletedTime := &now

	tests := []struct {
		name   string
		action func(sr *SettlementRun) (*RunEvent, error)
	}{
		{"close on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Close(0, 0, 0, 0, "", "", "", "u")
		}},
		{"generate statement on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.GenerateStatement("stmt_1", "u")
		}},
		{"approve on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Approve("approver_1", "u")
		}},
		{"initiate payment on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.InitiatePayment("u")
		}},
		{"settle on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Settle("u")
		}},
		{"dispute on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Dispute("reason", "u")
		}},
		{"mark adjustment pending on deleted run", func(sr *SettlementRun) (*RunEvent, error) {
			return sr.MarkAdjustmentPending("u")
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sr := &SettlementRun{Status: StatusOpen, Version: 1, DeletedAt: deletedTime}
			_, err := tt.action(sr)
			if !errors.Is(err, ErrDeletedRun) {
				t.Fatalf("expected ErrDeletedRun, got %v", err)
			}
		})
	}
}

// TestSettlementRun_Close_CarriesFinancialTotals verifies that Close stores the
// exact money totals passed by the caller (the aggregation itself happens in
// the usecase/repository layer, not in this domain method).
func TestSettlementRun_Close_CarriesFinancialTotals(t *testing.T) {
	sr := &SettlementRun{Status: StatusOpen, Version: 1}

	// Hand-traced: net = totalRevenue - totalCost is NOT computed here; Close
	// simply stores whatever net value the caller supplies.
	totalCost := int64(150000)    // e.g. 1500.00 in minor units
	totalRevenue := int64(200000) // e.g. 2000.00 in minor units
	netSettlement := totalRevenue - totalCost // 50000 == 500.00

	event, err := sr.Close(totalCost, totalRevenue, netSettlement, 12, "fx_1", "ecb", "snapshot-2026-06-30", "user_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sr.TotalCostMinorUnits != 150000 {
		t.Errorf("expected total cost 150000, got %d", sr.TotalCostMinorUnits)
	}
	if sr.TotalRevenueMinorUnits != 200000 {
		t.Errorf("expected total revenue 200000, got %d", sr.TotalRevenueMinorUnits)
	}
	if sr.NetSettlementMinorUnits != 50000 {
		t.Errorf("expected net settlement 50000, got %d", sr.NetSettlementMinorUnits)
	}
	if sr.CostLineCount != 12 {
		t.Errorf("expected cost line count 12, got %d", sr.CostLineCount)
	}
	if event.NetSettlementMinorUnits != 50000 {
		t.Errorf("expected event net settlement 50000, got %d", event.NetSettlementMinorUnits)
	}
}
