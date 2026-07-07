package dispute

import (
	"errors"
	"testing"
	"time"
)

func TestSettlementDispute_Open(t *testing.T) {
	t.Run("opens a valid dispute in OPEN status", func(t *testing.T) {
		d := &SettlementDispute{}
		event, err := d.Open("d_1", "tn_1", "brand_1", "run_1", "partner_1", "amount mismatch", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if d.Status != StatusOpen {
			t.Errorf("expected status %s, got %s", StatusOpen, d.Status)
		}
		if d.Version != 1 {
			t.Errorf("expected version 1, got %d", d.Version)
		}
		if event.EventType != "SettlementDisputeOpened" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
		if event.NewState != StatusOpen {
			t.Errorf("expected new state %s, got %s", StatusOpen, event.NewState)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		d := &SettlementDispute{}
		_, err := d.Open("d_1", "", "brand_1", "run_1", "partner_1", "amount mismatch", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing run ID", func(t *testing.T) {
		d := &SettlementDispute{}
		_, err := d.Open("d_1", "tn_1", "brand_1", "", "partner_1", "amount mismatch", "user_1")
		if !errors.Is(err, ErrMissingRunID) {
			t.Fatalf("expected ErrMissingRunID, got %v", err)
		}
	})

	t.Run("rejects missing reason", func(t *testing.T) {
		d := &SettlementDispute{}
		_, err := d.Open("d_1", "tn_1", "brand_1", "run_1", "partner_1", "", "user_1")
		if !errors.Is(err, ErrMissingReason) {
			t.Fatalf("expected ErrMissingReason, got %v", err)
		}
	})
}

func TestSettlementDispute_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(d *SettlementDispute) (*DisputeEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"investigate from open", StatusOpen, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Investigate("assignee_1", "u") }, StatusUnderInvestigation, false},
		{"investigate from resolved fails", StatusResolved, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Investigate("assignee_1", "u") }, "", true},
		{"investigate from rejected fails", StatusRejected, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Investigate("assignee_1", "u") }, "", true},
		{"resolve from open", StatusOpen, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Resolve("resolved", nil, "", "u") }, StatusResolved, false},
		{"resolve from under investigation", StatusUnderInvestigation, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Resolve("resolved", nil, "", "u") }, StatusResolved, false},
		{"resolve from escalated", StatusEscalated, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Resolve("resolved", nil, "", "u") }, StatusResolved, false},
		{"resolve from resolved fails (terminal)", StatusResolved, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Resolve("resolved", nil, "", "u") }, "", true},
		{"reject from open", StatusOpen, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Reject("rejected", "u") }, StatusRejected, false},
		{"reject from under investigation", StatusUnderInvestigation, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Reject("rejected", "u") }, StatusRejected, false},
		{"reject from escalated", StatusEscalated, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Reject("rejected", "u") }, StatusRejected, false},
		{"reject from rejected fails (terminal)", StatusRejected, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Reject("rejected", "u") }, "", true},
		{"escalate from under investigation", StatusUnderInvestigation, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Escalate("u") }, StatusEscalated, false},
		{"escalate from open fails", StatusOpen, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Escalate("u") }, "", true},
		{"escalate from escalated fails", StatusEscalated, func(d *SettlementDispute) (*DisputeEvent, error) { return d.Escalate("u") }, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &SettlementDispute{Status: tt.from, Version: 1}
			event, err := tt.action(d)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidDisputeState) {
					t.Errorf("expected ErrInvalidDisputeState, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if d.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, d.Status)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestSettlementDispute_DeletedGuard(t *testing.T) {
	now := time.Now().UTC()
	deletedTime := &now

	tests := []struct {
		name   string
		action func(d *SettlementDispute) (*DisputeEvent, error)
	}{
		{"investigate on deleted dispute", func(d *SettlementDispute) (*DisputeEvent, error) { return d.Investigate("a", "u") }},
		{"resolve on deleted dispute", func(d *SettlementDispute) (*DisputeEvent, error) { return d.Resolve("n", nil, "", "u") }},
		{"reject on deleted dispute", func(d *SettlementDispute) (*DisputeEvent, error) { return d.Reject("n", "u") }},
		{"escalate on deleted dispute", func(d *SettlementDispute) (*DisputeEvent, error) { return d.Escalate("u") }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &SettlementDispute{Status: StatusOpen, Version: 1, DeletedAt: deletedTime}
			_, err := tt.action(d)
			if !errors.Is(err, ErrDeletedDispute) {
				t.Fatalf("expected ErrDeletedDispute, got %v", err)
			}
		})
	}
}

func TestSettlementDispute_ResolveRecordsAdjustment(t *testing.T) {
	d := &SettlementDispute{Status: StatusOpen, Version: 1}
	adjustment := int64(-5000)

	_, err := d.Resolve("partial refund agreed", &adjustment, "USD", "user_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.AdjustmentAmountMinorUnits == nil || *d.AdjustmentAmountMinorUnits != -5000 {
		t.Errorf("expected adjustment -5000, got %+v", d.AdjustmentAmountMinorUnits)
	}
	if d.CurrencyCode != "USD" {
		t.Errorf("expected currency USD, got %s", d.CurrencyCode)
	}
	if d.ResolvedAt == nil {
		t.Errorf("expected ResolvedAt to be set")
	}
}
