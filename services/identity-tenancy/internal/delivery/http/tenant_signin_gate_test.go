package http

import (
	"context"
	"errors"
	"testing"

	"zoikonex/identity-tenancy/internal/domain/tenant"
)

// fakeTenantUC implements tenantUC.TenantUsecase; only GetTenant is exercised.
type fakeTenantUC struct {
	t   *tenant.Tenant
	err error
}

func (f *fakeTenantUC) ProvisionTenant(context.Context, string, string, string, []tenant.Brand) error {
	return nil
}
func (f *fakeTenantUC) ActivateTenant(context.Context, string) error           { return nil }
func (f *fakeTenantUC) SuspendTenant(context.Context, string, string) error    { return nil }
func (f *fakeTenantUC) ReactivateTenant(context.Context, string) error         { return nil }
func (f *fakeTenantUC) ArchiveTenant(context.Context, string) error            { return nil }
func (f *fakeTenantUC) ListTenants(context.Context) ([]tenant.Tenant, error)   { return nil, nil }
func (f *fakeTenantUC) ResolveTenantByDomain(context.Context, string) (*tenant.Tenant, error) {
	return nil, nil
}
func (f *fakeTenantUC) AddBrand(context.Context, string, string, string) (*tenant.Brand, error) {
	return nil, nil
}
func (f *fakeTenantUC) ListBrands(context.Context, string) ([]tenant.Brand, error) { return nil, nil }
func (f *fakeTenantUC) GetTenant(context.Context, string) (*tenant.Tenant, error) {
	return f.t, f.err
}

// Only an Active tenant may mint or refresh a session. A provisioned-but-never-
// activated tenant used to sign in exactly like an active one, which made both
// the activation step and the console's suspend button cosmetic.
func TestTenantSignInBlockedReason(t *testing.T) {
	cases := []struct {
		name    string
		tenant  *tenant.Tenant
		blocked bool
	}{
		{"active signs in", &tenant.Tenant{Status: tenant.StateActive}, false},
		{"provisioned is blocked", &tenant.Tenant{Status: tenant.StateProvisioned}, true},
		{"suspended is blocked", &tenant.Tenant{Status: tenant.StateSuspended}, true},
		{"archived is blocked", &tenant.Tenant{Status: tenant.StateArchived}, true},
		{"unknown status is blocked", &tenant.Tenant{Status: "Whatever"}, true},
		{"missing tenant is blocked", nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &HTTPHandler{tenantUC: &fakeTenantUC{t: tc.tenant}}
			reason, err := h.tenantSignInBlockedReason(context.Background(), "tenant-id")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := reason != ""; got != tc.blocked {
				t.Fatalf("blocked = %v (reason %q), want %v", got, reason, tc.blocked)
			}
		})
	}
}

// A lookup failure must surface as an error, never as an empty reason — an
// empty reason means "sign-in allowed", so swallowing the error would turn a
// database blip into an open door.
func TestTenantSignInBlockedReasonPropagatesLookupError(t *testing.T) {
	h := &HTTPHandler{tenantUC: &fakeTenantUC{err: errors.New("db down")}}
	reason, err := h.tenantSignInBlockedReason(context.Background(), "tenant-id")
	if err == nil {
		t.Fatalf("expected the lookup error to propagate, got reason %q", reason)
	}
}
