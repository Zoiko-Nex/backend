package order

import (
	"errors"
	"testing"
)

func validCreateArgs() (id, tenantID, brandID, customerID, accountID, subscriberID,
	orderType, catalogVersionID, policyVersionID, jurisdictionCode,
	countryCode, currencyCode, dataResidencyRegion,
	workflowID, causationID, correlationID, traceID, sourceSystem, createdBy string) {
	return "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
		TypeNewService, "cat_v1", "pol_v1", "US",
		"US", "USD", "us-east-1",
		"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1"
}

func TestOrder_Create(t *testing.T) {
	t.Run("creates a valid order in PENDING state", func(t *testing.T) {
		o := &Order{}
		event, err := o.Create(validCreateArgs())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if o.Status != StatusPending {
			t.Errorf("expected status %s, got %s", StatusPending, o.Status)
		}
		if o.Version != 1 {
			t.Errorf("expected version 1, got %d", o.Version)
		}
		if event.EventType != "ordering.order.created.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		o := &Order{}
		_, err := o.Create("ord_1", "", "brand_1", "cust_1", "acc_1", "sub_1",
			TypeNewService, "cat_v1", "pol_v1", "US",
			"US", "USD", "us-east-1",
			"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing customer ID", func(t *testing.T) {
		o := &Order{}
		_, err := o.Create("ord_1", "tn_1", "brand_1", "", "acc_1", "sub_1",
			TypeNewService, "cat_v1", "pol_v1", "US",
			"US", "USD", "us-east-1",
			"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingCustomerID) {
			t.Fatalf("expected ErrMissingCustomerID, got %v", err)
		}
	})

	t.Run("rejects missing account ID", func(t *testing.T) {
		o := &Order{}
		_, err := o.Create("ord_1", "tn_1", "brand_1", "cust_1", "", "sub_1",
			TypeNewService, "cat_v1", "pol_v1", "US",
			"US", "USD", "us-east-1",
			"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingAccountID) {
			t.Fatalf("expected ErrMissingAccountID, got %v", err)
		}
	})

	t.Run("rejects invalid order type", func(t *testing.T) {
		o := &Order{}
		_, err := o.Create("ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			"NOT_A_TYPE", "cat_v1", "pol_v1", "US",
			"US", "USD", "us-east-1",
			"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrInvalidOrderType) {
			t.Fatalf("expected ErrInvalidOrderType, got %v", err)
		}
	})

	t.Run("rejects missing data residency region", func(t *testing.T) {
		o := &Order{}
		_, err := o.Create("ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			TypeNewService, "cat_v1", "pol_v1", "US",
			"US", "USD", "",
			"wf_1", "cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing data residency region")
		}
	})
}

func TestOrder_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(o *Order) (*OrderEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"begin validation from pending", StatusPending, func(o *Order) (*OrderEvent, error) { return o.BeginValidation("c", "u") }, StatusValidating, false},
		{"begin validation from confirmed fails", StatusConfirmed, func(o *Order) (*OrderEvent, error) { return o.BeginValidation("c", "u") }, "", true},
		{"confirm from validating", StatusValidating, func(o *Order) (*OrderEvent, error) { return o.Confirm("c", "u") }, StatusConfirmed, false},
		{"confirm from pending fails", StatusPending, func(o *Order) (*OrderEvent, error) { return o.Confirm("c", "u") }, "", true},
		{"start provisioning from confirmed", StatusConfirmed, func(o *Order) (*OrderEvent, error) { return o.StartProvisioning("c", "u") }, StatusProvisioning, false},
		{"start provisioning from pending fails", StatusPending, func(o *Order) (*OrderEvent, error) { return o.StartProvisioning("c", "u") }, "", true},
		{"activate from provisioning", StatusProvisioning, func(o *Order) (*OrderEvent, error) { return o.Activate("c", "ev", "u") }, StatusActive, false},
		{"activate from confirmed fails", StatusConfirmed, func(o *Order) (*OrderEvent, error) { return o.Activate("c", "ev", "u") }, "", true},
		{"complete from active", StatusActive, func(o *Order) (*OrderEvent, error) { return o.Complete("c", "ev", "u") }, StatusCompleted, false},
		{"complete from provisioning fails", StatusProvisioning, func(o *Order) (*OrderEvent, error) { return o.Complete("c", "ev", "u") }, "", true},
		{"fail from validating", StatusValidating, func(o *Order) (*OrderEvent, error) { return o.Fail("reason", "c", "u") }, StatusFailed, false},
		{"fail from provisioning", StatusProvisioning, func(o *Order) (*OrderEvent, error) { return o.Fail("reason", "c", "u") }, StatusFailed, false},
		{"fail from active fails (not a legal target)", StatusActive, func(o *Order) (*OrderEvent, error) { return o.Fail("reason", "c", "u") }, "", true},
		{"cancel from pending", StatusPending, func(o *Order) (*OrderEvent, error) { return o.Cancel("reason", "c", "u") }, StatusCancelled, false},
		{"cancel from confirmed", StatusConfirmed, func(o *Order) (*OrderEvent, error) { return o.Cancel("reason", "c", "u") }, StatusCancelled, false},
		{"cancel from active", StatusActive, func(o *Order) (*OrderEvent, error) { return o.Cancel("reason", "c", "u") }, StatusCancelled, false},
		{"cancel from failed fails (terminal)", StatusFailed, func(o *Order) (*OrderEvent, error) { return o.Cancel("reason", "c", "u") }, "", true},
		{"cancel from cancelled fails (terminal)", StatusCancelled, func(o *Order) (*OrderEvent, error) { return o.Cancel("reason", "c", "u") }, "", true},
		{"cancel from completed fails (terminal)", StatusCompleted, func(o *Order) (*OrderEvent, error) { return o.Cancel("reason", "c", "u") }, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := &Order{Status: tt.from, Version: 1}
			event, err := tt.action(o)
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
			if o.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, o.Status)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestOrder_UnknownStateTransition(t *testing.T) {
	o := &Order{Status: "SOME_UNKNOWN_STATE", Version: 1}
	_, err := o.Confirm("c", "u")
	if !errors.Is(err, ErrInvalidLifecycleTransition) {
		t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
	}
}
