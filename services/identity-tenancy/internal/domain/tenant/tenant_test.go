package tenant

import (
	"testing"
)

func validBrand() Brand {
	return Brand{ID: "brand_1", Name: "Acme", CodeName: "acme"}
}

func TestBrand_Validate(t *testing.T) {
	tests := []struct {
		name    string
		brand   Brand
		wantErr bool
	}{
		{"valid brand", validBrand(), false},
		{"missing id", Brand{Name: "Acme", CodeName: "acme"}, true},
		{"missing name", Brand{ID: "brand_1", CodeName: "acme"}, true},
		{"invalid code name", Brand{ID: "brand_1", Name: "Acme", CodeName: "Not Valid!"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.brand.Validate()
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestTenant_Validate(t *testing.T) {
	tests := []struct {
		name    string
		tenant  Tenant
		wantErr error
	}{
		{"valid tenant", Tenant{ID: "tn_1", Name: "Acme Corp", DomainSuffix: "acme.com", Brands: []Brand{validBrand()}}, nil},
		{"missing id", Tenant{Name: "Acme Corp", DomainSuffix: "acme.com", Brands: []Brand{validBrand()}}, nil},
		{"invalid domain", Tenant{ID: "tn_1", Name: "Acme Corp", DomainSuffix: "not a domain", Brands: []Brand{validBrand()}}, ErrInvalidDomain},
		{"no brands", Tenant{ID: "tn_1", Name: "Acme Corp", DomainSuffix: "acme.com"}, ErrNoBrands},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.tenant.Validate()
			if tt.name == "missing id" {
				if err == nil {
					t.Fatalf("expected error for missing tenant id, got nil")
				}
				return
			}
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestTenant_Provision(t *testing.T) {
	t.Run("valid provisioning succeeds", func(t *testing.T) {
		tn := &Tenant{}
		event, err := tn.Provision("tn_1", "Acme Corp", "acme.com", []Brand{validBrand()})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tn.Status != StateProvisioned {
			t.Errorf("expected status %s, got %s", StateProvisioned, tn.Status)
		}
		if tn.Version != 1 {
			t.Errorf("expected version 1, got %d", tn.Version)
		}
		if event.EventType != "TenantProvisioned" {
			t.Errorf("expected event type TenantProvisioned, got %s", event.EventType)
		}
	})

	t.Run("invalid domain rejects provisioning", func(t *testing.T) {
		tn := &Tenant{}
		_, err := tn.Provision("tn_1", "Acme Corp", "not a domain", []Brand{validBrand()})
		if err != ErrInvalidDomain {
			t.Fatalf("expected ErrInvalidDomain, got %v", err)
		}
	})

	t.Run("no brands rejects provisioning", func(t *testing.T) {
		tn := &Tenant{}
		_, err := tn.Provision("tn_1", "Acme Corp", "acme.com", nil)
		if err != ErrNoBrands {
			t.Fatalf("expected ErrNoBrands, got %v", err)
		}
	})
}

func TestTenant_Activate(t *testing.T) {
	tests := []struct {
		name         string
		initialState string
		wantErr      error
	}{
		{"from provisioned succeeds", StateProvisioned, nil},
		{"from suspended succeeds", StateSuspended, nil},
		{"from active fails", StateActive, ErrInvalidTenantState},
		{"from archived fails", StateArchived, ErrInvalidTenantState},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tn := &Tenant{ID: "tn_1", Status: tt.initialState}
			event, err := tn.Activate()
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tn.Status != StateActive {
				t.Errorf("expected status %s, got %s", StateActive, tn.Status)
			}
			if event.EventType != "TenantActivated" {
				t.Errorf("expected event type TenantActivated, got %s", event.EventType)
			}
		})
	}
}

func TestTenant_Suspend(t *testing.T) {
	tests := []struct {
		name         string
		initialState string
		wantErr      error
	}{
		{"from active succeeds", StateActive, nil},
		{"from provisioned fails", StateProvisioned, ErrInvalidTenantState},
		{"from suspended fails", StateSuspended, ErrInvalidTenantState},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tn := &Tenant{ID: "tn_1", Status: tt.initialState}
			event, err := tn.Suspend("policy violation")
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tn.Status != StateSuspended {
				t.Errorf("expected status %s, got %s", StateSuspended, tn.Status)
			}
			if event.Reason != "policy violation" {
				t.Errorf("expected reason preserved, got %s", event.Reason)
			}
		})
	}
}

func TestTenant_Reactivate(t *testing.T) {
	t.Run("from suspended succeeds", func(t *testing.T) {
		tn := &Tenant{ID: "tn_1", Status: StateSuspended}
		event, err := tn.Reactivate()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tn.Status != StateActive {
			t.Errorf("expected status %s, got %s", StateActive, tn.Status)
		}
		if event.EventType != "TenantReactivated" {
			t.Errorf("expected event type TenantReactivated, got %s", event.EventType)
		}
	})

	t.Run("from active fails", func(t *testing.T) {
		tn := &Tenant{ID: "tn_1", Status: StateActive}
		_, err := tn.Reactivate()
		if err != ErrInvalidTenantState {
			t.Fatalf("expected ErrInvalidTenantState, got %v", err)
		}
	})
}

func TestTenant_Archive(t *testing.T) {
	t.Run("from suspended succeeds", func(t *testing.T) {
		tn := &Tenant{ID: "tn_1", Status: StateSuspended}
		event, err := tn.Archive()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tn.Status != StateArchived {
			t.Errorf("expected status %s, got %s", StateArchived, tn.Status)
		}
		if event.EventType != "TenantArchived" {
			t.Errorf("expected event type TenantArchived, got %s", event.EventType)
		}
	})

	t.Run("from active fails", func(t *testing.T) {
		tn := &Tenant{ID: "tn_1", Status: StateActive}
		_, err := tn.Archive()
		if err != ErrInvalidTenantState {
			t.Fatalf("expected ErrInvalidTenantState, got %v", err)
		}
	})
}

func TestTenancyDomainService_EditConfiguration(t *testing.T) {
	svc := NewTenancyDomainService()

	t.Run("allows edit when tenant is active", func(t *testing.T) {
		tn := &Tenant{Status: StateActive}
		called := false
		err := svc.EditConfiguration(tn, func() error {
			called = true
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !called {
			t.Errorf("expected update function to be called")
		}
	})

	t.Run("rejects edit when tenant is not active", func(t *testing.T) {
		tn := &Tenant{Status: StateSuspended}
		called := false
		err := svc.EditConfiguration(tn, func() error {
			called = true
			return nil
		})
		if err != ErrInactiveConfig {
			t.Fatalf("expected ErrInactiveConfig, got %v", err)
		}
		if called {
			t.Errorf("expected update function not to be called")
		}
	})
}
