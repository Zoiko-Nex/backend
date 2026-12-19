package provisioning

import (
	"errors"
	"testing"
)

func validCreateArgs() (id, orderID, tenantID, brandID, customerID, accountID, subscriberID,
	productID, networkIdentity, serviceType, jurisdictionCode, dataResidencyRegion,
	causationID, correlationID, traceID, sourceSystem, createdBy string) {
	return "prov_1", "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
		"prod_1", "iccid_or_msisdn_1", "MOBILE_VOICE", "US", "us-east-1",
		"cau_1", "cor_1", "trace_1", "order-management", "user_1"
}

func TestProvisioningRecord_Create(t *testing.T) {
	t.Run("creates a valid record in PENDING state", func(t *testing.T) {
		p := &ProvisioningRecord{}
		event, err := p.Create(validCreateArgs())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Status != StatusPending {
			t.Errorf("expected status %s, got %s", StatusPending, p.Status)
		}
		if p.Version != 1 {
			t.Errorf("expected version 1, got %d", p.Version)
		}
		if event.EventType != "provisioning.record.created.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		p := &ProvisioningRecord{}
		_, err := p.Create("prov_1", "ord_1", "", "brand_1", "cust_1", "acc_1", "sub_1",
			"prod_1", "net_1", "MOBILE_VOICE", "US", "us-east-1",
			"cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing order ID", func(t *testing.T) {
		p := &ProvisioningRecord{}
		_, err := p.Create("prov_1", "", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			"prod_1", "net_1", "MOBILE_VOICE", "US", "us-east-1",
			"cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingOrderID) {
			t.Fatalf("expected ErrMissingOrderID, got %v", err)
		}
	})

	t.Run("rejects missing data residency region", func(t *testing.T) {
		p := &ProvisioningRecord{}
		_, err := p.Create("prov_1", "ord_1", "tn_1", "brand_1", "cust_1", "acc_1", "sub_1",
			"prod_1", "net_1", "MOBILE_VOICE", "US", "",
			"cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing data residency region")
		}
	})
}

func TestProvisioningRecord_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(p *ProvisioningRecord) (*ProvisioningEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"start from pending", StatusPending, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Start("c", "u") }, StatusInProgress, false},
		{"start from activated fails", StatusActivated, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Start("c", "u") }, "", true},
		{"activate from in_progress", StatusInProgress, func(p *ProvisioningRecord) (*ProvisioningEvent, error) {
			return p.Activate("ref", "net_id", "c", "ev", "u")
		}, StatusActivated, false},
		{"activate from pending fails", StatusPending, func(p *ProvisioningRecord) (*ProvisioningEvent, error) {
			return p.Activate("ref", "net_id", "c", "ev", "u")
		}, "", true},
		{"suspend from activated", StatusActivated, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Suspend("reason", "c", "u") }, StatusSuspended, false},
		{"suspend from pending fails", StatusPending, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Suspend("reason", "c", "u") }, "", true},
		{"reactivate from suspended", StatusSuspended, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Reactivate("c", "u") }, StatusActivated, false},
		{"reactivate from activated fails", StatusActivated, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Reactivate("c", "u") }, "", true},
		{"deactivate from activated", StatusActivated, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Deactivate("reason", "c", "ev", "u") }, StatusDeactivated, false},
		{"deactivate from suspended", StatusSuspended, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Deactivate("reason", "c", "ev", "u") }, StatusDeactivated, false},
		{"deactivate from pending fails", StatusPending, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Deactivate("reason", "c", "ev", "u") }, "", true},
		{"fail from pending", StatusPending, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Fail("reason", "c", "u") }, StatusFailed, false},
		{"fail from in_progress", StatusInProgress, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Fail("reason", "c", "u") }, StatusFailed, false},
		{"fail from activated fails (not a legal target)", StatusActivated, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Fail("reason", "c", "u") }, "", true},
		{"deactivate from deactivated fails (terminal)", StatusDeactivated, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Deactivate("reason", "c", "ev", "u") }, "", true},
		{"start from failed fails (terminal)", StatusFailed, func(p *ProvisioningRecord) (*ProvisioningEvent, error) { return p.Start("c", "u") }, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &ProvisioningRecord{Status: tt.from, Version: 1}
			event, err := tt.action(p)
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
			if p.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, p.Status)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestProvisioningRecord_UnknownStateTransition(t *testing.T) {
	p := &ProvisioningRecord{Status: "SOME_UNKNOWN_STATE", Version: 1}
	_, err := p.Start("c", "u")
	if !errors.Is(err, ErrInvalidLifecycleTransition) {
		t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
	}
}

func TestProvisioningRecord_Activate_UpdatesNetworkIdentityAndProviderRef(t *testing.T) {
	p := &ProvisioningRecord{Status: StatusInProgress, Version: 1, NetworkIdentity: "old_identity"}
	_, err := p.Activate("provider_ref_1", "new_identity", "c", "ev", "u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.ProviderRef != "provider_ref_1" {
		t.Errorf("expected provider ref to be set, got %s", p.ProviderRef)
	}
	if p.NetworkIdentity != "new_identity" {
		t.Errorf("expected network identity to be updated, got %s", p.NetworkIdentity)
	}
}

func TestProvisioningRecord_Activate_KeepsNetworkIdentityWhenEmpty(t *testing.T) {
	p := &ProvisioningRecord{Status: StatusInProgress, Version: 1, NetworkIdentity: "old_identity"}
	_, err := p.Activate("provider_ref_1", "", "c", "ev", "u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.NetworkIdentity != "old_identity" {
		t.Errorf("expected network identity to remain unchanged, got %s", p.NetworkIdentity)
	}
}
