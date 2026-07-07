package customer

import (
	"errors"
	"testing"
)

func TestCustomer_Create(t *testing.T) {
	t.Run("creates a valid customer in DRAFT/KYC PENDING", func(t *testing.T) {
		c := &Customer{}
		event, err := c.Create("cust_1", "party_1", "tn_1", "brand_1", TypeRetail, "SMB",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if c.LifecycleStatus != StatusDraft {
			t.Errorf("expected status %s, got %s", StatusDraft, c.LifecycleStatus)
		}
		if c.KYCStatus != KYCPending {
			t.Errorf("expected KYC status %s, got %s", KYCPending, c.KYCStatus)
		}
		if event.EventType != "customer.customer.created.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing party id", func(t *testing.T) {
		c := &Customer{}
		_, err := c.Create("cust_1", "", "tn_1", "brand_1", TypeRetail, "SMB",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1")
		if !errors.Is(err, ErrMissingPartyID) {
			t.Fatalf("expected ErrMissingPartyID, got %v", err)
		}
	})

	t.Run("rejects invalid customer type", func(t *testing.T) {
		c := &Customer{}
		_, err := c.Create("cust_1", "party_1", "tn_1", "brand_1", "NOT_A_TYPE", "SMB",
			"us-east", "US", "cau_1", "cor_1", "trace_1", "customer-account", "user_1")
		if !errors.Is(err, ErrInvalidCustomerType) {
			t.Fatalf("expected ErrInvalidCustomerType, got %v", err)
		}
	})
}

func TestCustomer_LifecycleTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(c *Customer) (*CustomerEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"submit for KYC from draft", StatusDraft, func(c *Customer) (*CustomerEvent, error) { return c.SubmitForKYC("c", "u") }, StatusPendingKYC, false},
		{"submit for KYC from active fails", StatusActive, func(c *Customer) (*CustomerEvent, error) { return c.SubmitForKYC("c", "u") }, "", true},
		{"activate from pending KYC", StatusPendingKYC, func(c *Customer) (*CustomerEvent, error) { return c.Activate("c", "ev_1", "u") }, StatusActive, false},
		{"activate from draft fails", StatusDraft, func(c *Customer) (*CustomerEvent, error) { return c.Activate("c", "ev_1", "u") }, "", true},
		{"suspend from active", StatusActive, func(c *Customer) (*CustomerEvent, error) { return c.Suspend("reason", "c", "u") }, StatusSuspended, false},
		{"suspend from draft fails", StatusDraft, func(c *Customer) (*CustomerEvent, error) { return c.Suspend("reason", "c", "u") }, "", true},
		{"reactivate from suspended", StatusSuspended, func(c *Customer) (*CustomerEvent, error) { return c.Reactivate("c", "u") }, StatusActive, false},
		{"reactivate from active fails", StatusActive, func(c *Customer) (*CustomerEvent, error) { return c.Reactivate("c", "u") }, "", true},
		{"terminate from active", StatusActive, func(c *Customer) (*CustomerEvent, error) { return c.Terminate("reason", "c", "ev_1", "u") }, StatusTerminated, false},
		{"terminate from terminated fails (terminal)", StatusTerminated, func(c *Customer) (*CustomerEvent, error) { return c.Terminate("reason", "c", "ev_1", "u") }, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Customer{LifecycleStatus: tt.from, Version: 1}
			event, err := tt.action(c)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidLifecycleTransition) {
					t.Errorf("expected ErrInvalidLifecycleTransition, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.LifecycleStatus != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, c.LifecycleStatus)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestCustomer_ActivateSetsKYCApproved(t *testing.T) {
	c := &Customer{LifecycleStatus: StatusPendingKYC, KYCStatus: KYCInProgress, Version: 1}
	_, err := c.Activate("c", "ev_1", "u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c.KYCStatus != KYCApproved {
		t.Errorf("expected KYC status %s, got %s", KYCApproved, c.KYCStatus)
	}
}
