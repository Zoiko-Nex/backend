package authorization

import (
	"context"
	"errors"
	"testing"

	domain "zoikonex/identity-tenancy/internal/domain/authorization"
)

// A tenant user with tenant:auth:write must not be able to create a role whose
// name every service reads as admin authority.
func TestCreateRoleRejectsReservedNames(t *testing.T) {
	for _, name := range []string{"role_platform_admin", "Platform Owner", "role_tenant_admin", "Tenant Admin", "super_admin", " ROLE_PLATFORM_ADMIN ", "*"} {
		roles := newFakeRoleRepo()
		uc := newUsecase(roles, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), &fakeOutboxRepo{})
		err := uc.CreateRole(context.Background(), "r1", "t1", name, "")
		if !errors.Is(err, domain.ErrReservedRoleName) {
			t.Errorf("CreateRole(%q): want ErrReservedRoleName, got %v", name, err)
		}
		if len(roles.roles) != 0 {
			t.Errorf("CreateRole(%q) stored the role", name)
		}
	}

	roles := newFakeRoleRepo()
	uc := newUsecase(roles, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), &fakeOutboxRepo{})
	if err := uc.CreateRole(context.Background(), "r2", "t1", "Billing Operator", ""); err != nil {
		t.Fatalf("ordinary role name rejected: %v", err)
	}
}
