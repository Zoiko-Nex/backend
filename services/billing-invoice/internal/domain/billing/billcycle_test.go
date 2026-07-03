package billing

import (
	"errors"
	"testing"
	"time"
)

func TestBillCycle_Open(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name             string
		tenantID         string
		accountID        string
		customerID       string
		cycleType        string
		dataResidency    string
		cycleStart       time.Time
		cycleEnd         time.Time
		wantErr          error
		wantCycleType    string
		wantResidency    string
		wantStatus       string
	}{
		{
			name:          "happy path monthly cycle",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			customerID:    "cust-1",
			cycleType:     "MONTHLY",
			dataResidency: "eu-west-1",
			cycleStart:    start,
			cycleEnd:      end,
			wantCycleType: "MONTHLY",
			wantResidency: "eu-west-1",
			wantStatus:    BillCycleOpen,
		},
		{
			name:          "defaults cycle_type to MONTHLY when empty",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			customerID:    "cust-1",
			cycleType:     "",
			cycleStart:    start,
			cycleEnd:      end,
			wantCycleType: "MONTHLY",
			wantResidency: "us-east-1", // default
			wantStatus:    BillCycleOpen,
		},
		{
			name:       "missing tenant_id",
			tenantID:   "",
			accountID:  "acct-1",
			customerID: "cust-1",
			cycleType:  "MONTHLY",
			cycleStart: start,
			cycleEnd:   end,
			wantErr:    ErrMissingTenantID,
		},
		{
			name:       "missing account_id",
			tenantID:   "tenant-1",
			accountID:  "",
			customerID: "cust-1",
			cycleType:  "MONTHLY",
			cycleStart: start,
			cycleEnd:   end,
			wantErr:    ErrMissingAccountID,
		},
		{
			name:       "missing customer_id",
			tenantID:   "tenant-1",
			accountID:  "acct-1",
			customerID: "",
			cycleType:  "MONTHLY",
			cycleStart: start,
			cycleEnd:   end,
			wantErr:    ErrMissingCustomerID,
		},
		{
			name:       "invalid cycle type",
			tenantID:   "tenant-1",
			accountID:  "acct-1",
			customerID: "cust-1",
			cycleType:  "WEEKLY",
			cycleStart: start,
			cycleEnd:   end,
			wantErr:    ErrInvalidCycleType,
		},
		{
			name:       "end before start (boundary violation)",
			tenantID:   "tenant-1",
			accountID:  "acct-1",
			customerID: "cust-1",
			cycleType:  "MONTHLY",
			cycleStart: end,
			cycleEnd:   start,
			wantErr:    ErrInvalidCycleDates,
		},
		{
			name:       "end equal to start (zero-length window rejected)",
			tenantID:   "tenant-1",
			accountID:  "acct-1",
			customerID: "cust-1",
			cycleType:  "MONTHLY",
			cycleStart: start,
			cycleEnd:   start,
			wantErr:    ErrInvalidCycleDates,
		},
		{
			name:          "QUARTERLY cycle type accepted",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			customerID:    "cust-1",
			cycleType:     "QUARTERLY",
			cycleStart:    start,
			cycleEnd:      end,
			wantCycleType: "QUARTERLY",
			wantResidency: "us-east-1",
			wantStatus:    BillCycleOpen,
		},
		{
			name:          "ANNUAL cycle type accepted",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			customerID:    "cust-1",
			cycleType:     "ANNUAL",
			cycleStart:    start,
			cycleEnd:      end,
			wantCycleType: "ANNUAL",
			wantResidency: "us-east-1",
			wantStatus:    BillCycleOpen,
		},
		{
			name:          "CUSTOM cycle type accepted",
			tenantID:      "tenant-1",
			accountID:     "acct-1",
			customerID:    "cust-1",
			cycleType:     "CUSTOM",
			cycleStart:    start,
			cycleEnd:      end,
			wantCycleType: "CUSTOM",
			wantResidency: "us-east-1",
			wantStatus:    BillCycleOpen,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &BillCycle{}
			evt, err := b.Open("bc-1", tt.tenantID, "brand-1", tt.accountID, tt.customerID, tt.cycleType,
				tt.dataResidency, "US", "corr-1", tt.cycleStart, tt.cycleEnd)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				if evt != nil {
					t.Fatalf("expected nil event on error, got %+v", evt)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if b.CycleType != tt.wantCycleType {
				t.Errorf("CycleType = %q, want %q", b.CycleType, tt.wantCycleType)
			}
			if b.DataResidencyRegion != tt.wantResidency {
				t.Errorf("DataResidencyRegion = %q, want %q", b.DataResidencyRegion, tt.wantResidency)
			}
			if b.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", b.Status, tt.wantStatus)
			}
			if b.Version != 1 {
				t.Errorf("Version = %d, want 1", b.Version)
			}
			if evt == nil {
				t.Fatal("expected non-nil event")
			}
			if evt.EventType != "billing.bill_cycle.opened.v1" {
				t.Errorf("EventType = %q, want billing.bill_cycle.opened.v1", evt.EventType)
			}
			if evt.Status != BillCycleOpen {
				t.Errorf("event Status = %q, want %q", evt.Status, BillCycleOpen)
			}
			if b.CreatedAt.IsZero() || b.UpdatedAt.IsZero() {
				t.Error("expected CreatedAt/UpdatedAt to be set")
			}
		})
	}
}

func TestBillCycle_Close(t *testing.T) {
	tests := []struct {
		name       string
		fromStatus string
		wantErr    bool
	}{
		{name: "OPEN -> CLOSED is legal", fromStatus: BillCycleOpen, wantErr: false},
		{name: "CLOSED -> CLOSED is illegal (already closed)", fromStatus: BillCycleClosed, wantErr: true},
		{name: "INVOICED -> CLOSED is illegal (terminal state)", fromStatus: BillCycleInvoiced, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &BillCycle{Status: tt.fromStatus, Version: 1}
			evt, err := b.Close()
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidTransition) {
					t.Errorf("expected ErrInvalidTransition, got %v", err)
				}
				if b.Status != tt.fromStatus {
					t.Errorf("status must be unchanged on failed transition, got %q", b.Status)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if b.Status != BillCycleClosed {
				t.Errorf("Status = %q, want CLOSED", b.Status)
			}
			if b.Version != 2 {
				t.Errorf("Version = %d, want 2 (incremented)", b.Version)
			}
			if evt.EventType != "billing.bill_cycle.closed.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

func TestBillCycle_MarkInvoiced(t *testing.T) {
	tests := []struct {
		name       string
		fromStatus string
		wantErr    bool
	}{
		{name: "CLOSED -> INVOICED is legal", fromStatus: BillCycleClosed, wantErr: false},
		{name: "OPEN -> INVOICED is illegal (must close first)", fromStatus: BillCycleOpen, wantErr: true},
		{name: "INVOICED -> INVOICED is illegal (terminal)", fromStatus: BillCycleInvoiced, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &BillCycle{Status: tt.fromStatus, Version: 1}
			evt, err := b.MarkInvoiced()
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if b.Status != BillCycleInvoiced {
				t.Errorf("Status = %q, want INVOICED", b.Status)
			}
			if evt.EventType != "billing.bill_cycle.invoiced.v1" {
				t.Errorf("EventType = %q", evt.EventType)
			}
		})
	}
}

// TestBillCycle_Reopen verifies the documented CLOSED -> OPEN "reopen before
// invoicing" transition remains permitted, since it's an explicit business rule
// encoded in legalBillCycleTransitions.
func TestBillCycle_ReopenTransitionAllowed(t *testing.T) {
	b := &BillCycle{Status: BillCycleClosed, Version: 1}
	if err := b.transition(BillCycleOpen); err != nil {
		t.Fatalf("expected CLOSED -> OPEN to be permitted, got error: %v", err)
	}
	if b.Status != BillCycleOpen {
		t.Errorf("Status = %q, want OPEN", b.Status)
	}
}

func TestBillCycle_TransitionFromUnknownState(t *testing.T) {
	b := &BillCycle{Status: "BOGUS_STATE", Version: 1}
	_, err := b.Close()
	if err == nil {
		t.Fatal("expected error for unknown state")
	}
	if !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("expected ErrInvalidTransition, got %v", err)
	}
}
