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
			return sr.Close(RunTotals{CostMinorUnits: 10000, RevenueMinorUnits: 2000, Lines: 5}, "u")
		}, StatusClosed, false},
		{"close from closed fails", StatusClosed, func(sr *SettlementRun) (*RunEvent, error) {
			return sr.Close(RunTotals{CostMinorUnits: 10000, RevenueMinorUnits: 2000, Lines: 5}, "u")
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
			net := int64(5000)
			sr.NetSettlementMinorUnits = &net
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
			return sr.Close(RunTotals{}, "u")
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
	sr := &SettlementRun{Status: StatusOpen, Version: 1, CurrencyCode: "USD", SettlementCurrency: "USD"}

	event, err := sr.Close(RunTotals{CostMinorUnits: 150000, RevenueMinorUnits: 200000, Lines: 12}, "user_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sr.TotalCostMinorUnits != 150000 || sr.TotalRevenueMinorUnits != 200000 || sr.CostLineCount != 12 {
		t.Errorf("totals not stored: cost %d revenue %d lines %d", sr.TotalCostMinorUnits, sr.TotalRevenueMinorUnits, sr.CostLineCount)
	}
	// No settlement terms are approved, so Close sets no net amount
	// (ZN-PC-004 C04-07B). Margin is revenue minus cost.
	if sr.NetSettlementMinorUnits != nil || event.NetSettlementMinorUnits != nil {
		t.Errorf("net settlement must stay unset without approved terms, got run %v event %v", sr.NetSettlementMinorUnits, event.NetSettlementMinorUnits)
	}
	if got := sr.GrossMarginMinorUnits(); got != 50000 {
		t.Errorf("expected gross margin 50000, got %d", got)
	}
	if sr.FxRateID != "" || sr.FxRateSource != "" || sr.FxRateSnapshot != "" {
		t.Error("no FX source exists, so no FX fields may be set")
	}
}

// With no FX rate source, a run across two currencies is refused.
func TestSettlementRun_Close_RefusesCrossCurrency(t *testing.T) {
	for name, c := range map[string]struct {
		settlement string
		other      int
	}{
		"settlement currency differs": {"EUR", 0},
		"lines in another currency":   {"USD", 2},
	} {
		sr := &SettlementRun{Status: StatusOpen, Version: 1, CurrencyCode: "USD", SettlementCurrency: c.settlement}
		if _, err := sr.Close(RunTotals{CostMinorUnits: 1, OtherCurrencyLines: c.other}, "u"); err != ErrCrossCurrencyUnsupported {
			t.Errorf("%s: got %v, want ErrCrossCurrencyUnsupported", name, err)
		}
		if sr.Status != StatusOpen {
			t.Errorf("%s: run must stay open, got %s", name, sr.Status)
		}
	}
}

// TestSettlementRun_InitiatePayment_RefusedWithoutNetSettlement: an approved
// run whose settlement terms are not approved cannot be paid (ZN-PC-004
// C04-07B), and its state is left unchanged.
func TestSettlementRun_InitiatePayment_RefusedWithoutNetSettlement(t *testing.T) {
	sr := &SettlementRun{Status: StatusApproved, Version: 1, TotalCostMinorUnits: 70, TotalRevenueMinorUnits: 100}
	if _, err := sr.InitiatePayment("u"); !errors.Is(err, ErrSettlementTermsNotApproved) {
		t.Fatalf("expected ErrSettlementTermsNotApproved, got %v", err)
	}
	if sr.Status != StatusApproved || sr.PaymentInitiatedAt != nil {
		t.Errorf("refused payment must not change the run: status %s", sr.Status)
	}
}

// TestSettlementRun_GrossMargin covers positive, negative and zero margins,
// using the C04-07B example (revenue 100, cost 70 gives +30).
func TestSettlementRun_GrossMargin(t *testing.T) {
	for _, c := range []struct{ revenue, cost, want int64 }{{100, 70, 30}, {70, 100, -30}, {100, 100, 0}} {
		sr := &SettlementRun{TotalRevenueMinorUnits: c.revenue, TotalCostMinorUnits: c.cost}
		if got := sr.GrossMarginMinorUnits(); got != c.want {
			t.Errorf("revenue %d cost %d: expected margin %d, got %d", c.revenue, c.cost, c.want, got)
		}
	}
}
