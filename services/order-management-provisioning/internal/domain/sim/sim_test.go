package sim

import (
	"errors"
	"testing"
)

func validAddToInventoryArgs() (id, tenantID, brandID, iccid, eid, imsi, msisdn, simType,
	jurisdictionCode, dataResidencyRegion,
	causationID, correlationID, traceID, sourceSystem, createdBy string) {
	return "sim_1", "tn_1", "brand_1", "iccid_1", "", "imsi_1", "",
		TypePhysical, "US", "us-east-1",
		"cau_1", "cor_1", "trace_1", "order-management", "user_1"
}

func TestSIMRecord_AddToInventory(t *testing.T) {
	t.Run("adds a valid SIM in INVENTORY state", func(t *testing.T) {
		s := &SIMRecord{}
		event, err := s.AddToInventory(validAddToInventoryArgs())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if s.Status != StatusInventory {
			t.Errorf("expected status %s, got %s", StatusInventory, s.Status)
		}
		if s.Version != 1 {
			t.Errorf("expected version 1, got %d", s.Version)
		}
		if event.EventType != "sim.record.added_to_inventory.v1" {
			t.Errorf("unexpected event type %s", event.EventType)
		}
	})

	t.Run("rejects missing tenant ID", func(t *testing.T) {
		s := &SIMRecord{}
		_, err := s.AddToInventory("sim_1", "", "brand_1", "iccid_1", "", "imsi_1", "",
			TypePhysical, "US", "us-east-1",
			"cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingTenantID) {
			t.Fatalf("expected ErrMissingTenantID, got %v", err)
		}
	})

	t.Run("rejects missing ICCID", func(t *testing.T) {
		s := &SIMRecord{}
		_, err := s.AddToInventory("sim_1", "tn_1", "brand_1", "", "", "imsi_1", "",
			TypePhysical, "US", "us-east-1",
			"cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if !errors.Is(err, ErrMissingICCID) {
			t.Fatalf("expected ErrMissingICCID, got %v", err)
		}
	})

	t.Run("rejects missing data residency region", func(t *testing.T) {
		s := &SIMRecord{}
		_, err := s.AddToInventory("sim_1", "tn_1", "brand_1", "iccid_1", "", "imsi_1", "",
			TypePhysical, "US", "",
			"cau_1", "cor_1", "trace_1", "order-management", "user_1")
		if err == nil {
			t.Fatalf("expected error for missing data residency region")
		}
	})
}

func TestSIMRecord_StateTransitions(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		action  func(s *SIMRecord) (*SIMEvent, error)
		wantTo  string
		wantErr bool
	}{
		{"assign from inventory", StatusInventory, func(s *SIMRecord) (*SIMEvent, error) { return s.Assign("cust_1", "acc_1", "sub_1", "ord_1", "c", "u") }, StatusAssigned, false},
		{"assign from activated fails", StatusActivated, func(s *SIMRecord) (*SIMEvent, error) { return s.Assign("cust_1", "acc_1", "sub_1", "ord_1", "c", "u") }, "", true},
		{"activate from assigned", StatusAssigned, func(s *SIMRecord) (*SIMEvent, error) { return s.Activate("msisdn_1", "c", "ev", "u") }, StatusActivated, false},
		{"activate from inventory fails", StatusInventory, func(s *SIMRecord) (*SIMEvent, error) { return s.Activate("msisdn_1", "c", "ev", "u") }, "", true},
		{"suspend from activated", StatusActivated, func(s *SIMRecord) (*SIMEvent, error) { return s.Suspend("reason", "c", "u") }, StatusSuspended, false},
		{"suspend from assigned fails", StatusAssigned, func(s *SIMRecord) (*SIMEvent, error) { return s.Suspend("reason", "c", "u") }, "", true},
		{"reactivate from suspended", StatusSuspended, func(s *SIMRecord) (*SIMEvent, error) { return s.Reactivate("c", "u") }, StatusActivated, false},
		{"reactivate from activated fails", StatusActivated, func(s *SIMRecord) (*SIMEvent, error) { return s.Reactivate("c", "u") }, "", true},
		{"terminate from inventory", StatusInventory, func(s *SIMRecord) (*SIMEvent, error) { return s.Terminate("reason", "c", "ev", "u") }, StatusTerminated, false},
		{"terminate from assigned", StatusAssigned, func(s *SIMRecord) (*SIMEvent, error) { return s.Terminate("reason", "c", "ev", "u") }, StatusTerminated, false},
		{"terminate from activated", StatusActivated, func(s *SIMRecord) (*SIMEvent, error) { return s.Terminate("reason", "c", "ev", "u") }, StatusTerminated, false},
		{"terminate from suspended", StatusSuspended, func(s *SIMRecord) (*SIMEvent, error) { return s.Terminate("reason", "c", "ev", "u") }, StatusTerminated, false},
		{"terminate from terminated fails (terminal)", StatusTerminated, func(s *SIMRecord) (*SIMEvent, error) { return s.Terminate("reason", "c", "ev", "u") }, "", true},
		{"replace from assigned", StatusAssigned, func(s *SIMRecord) (*SIMEvent, error) { return s.Replace("reason", "c", "ev", "u") }, StatusReplaced, false},
		{"replace from activated", StatusActivated, func(s *SIMRecord) (*SIMEvent, error) { return s.Replace("reason", "c", "ev", "u") }, StatusReplaced, false},
		{"replace from suspended", StatusSuspended, func(s *SIMRecord) (*SIMEvent, error) { return s.Replace("reason", "c", "ev", "u") }, StatusReplaced, false},
		{"replace from inventory fails", StatusInventory, func(s *SIMRecord) (*SIMEvent, error) { return s.Replace("reason", "c", "ev", "u") }, "", true},
		{"replace from replaced fails (terminal)", StatusReplaced, func(s *SIMRecord) (*SIMEvent, error) { return s.Replace("reason", "c", "ev", "u") }, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &SIMRecord{Status: tt.from, Version: 1}
			event, err := tt.action(s)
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
			if s.Status != tt.wantTo {
				t.Errorf("expected status %s, got %s", tt.wantTo, s.Status)
			}
			if event == nil {
				t.Errorf("expected non-nil event")
			}
		})
	}
}

func TestSIMRecord_UnknownStateTransition(t *testing.T) {
	s := &SIMRecord{Status: "SOME_UNKNOWN_STATE", Version: 1}
	_, err := s.Assign("cust_1", "acc_1", "sub_1", "ord_1", "c", "u")
	if !errors.Is(err, ErrInvalidLifecycleTransition) {
		t.Fatalf("expected ErrInvalidLifecycleTransition, got %v", err)
	}
}

func TestSIMRecord_Activate_UpdatesMSISDNWhenProvided(t *testing.T) {
	s := &SIMRecord{Status: StatusAssigned, Version: 1, MSISDN: "old_msisdn"}
	_, err := s.Activate("new_msisdn", "c", "ev", "u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.MSISDN != "new_msisdn" {
		t.Errorf("expected MSISDN to be updated, got %s", s.MSISDN)
	}
}

func TestSIMRecord_Activate_KeepsMSISDNWhenEmpty(t *testing.T) {
	s := &SIMRecord{Status: StatusAssigned, Version: 1, MSISDN: "old_msisdn"}
	_, err := s.Activate("", "c", "ev", "u")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.MSISDN != "old_msisdn" {
		t.Errorf("expected MSISDN to remain unchanged, got %s", s.MSISDN)
	}
}
