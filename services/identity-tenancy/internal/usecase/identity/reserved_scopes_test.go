package identity

import (
	"context"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/user"
)

// A client credential's allowed scopes become the roles claim of every token
// it is issued. They must not carry a platform- or tenant-admin identifier.
func TestRegisterClientRefusesReservedScopes(t *testing.T) {
	for _, reserved := range []string{"role_platform_admin", "Platform Owner", "super_admin", "role_tenant_admin", "Tenant Admin"} {
		repo := newFakeServiceAccountRepo()
		repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: "Active", CreatedAt: time.Now()}
		uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})
		err := uc.RegisterClient(context.Background(), "cc_1", "sa_1", "client-1", "hash", nil,
			[]string{"integration:connector:read", reserved})
		if err == nil {
			t.Errorf("a client with allowed scope %q was registered", reserved)
		}
		if len(repo.clientsByID) != 0 {
			t.Errorf("scope %q: refused, but the client was stored", reserved)
		}
	}

	// Positive control.
	repo := newFakeServiceAccountRepo()
	repo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: "Active", CreatedAt: time.Now()}
	uc := NewServiceAccountUsecase(repo, &fakeOutboxRepo{}, &fakeTxManager{})
	if err := uc.RegisterClient(context.Background(), "cc_1", "sa_1", "client-1", "hash", nil,
		[]string{"integration:connector:read"}); err != nil {
		t.Fatalf("an ordinary client was refused: %v", err)
	}
}
