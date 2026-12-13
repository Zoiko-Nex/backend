package authorization

import (
	"context"
	"errors"
	"testing"

	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/user"
)

func newUsecase(roleRepo *fakeRoleRepo, permRepo *fakePermissionRepo, policyRepo *fakeAccessPolicyRepo, groupRepo *fakeGroupRepo, outbox *fakeOutboxRepo) AuthorizationUsecase {
	// Empty by default: GetByID returns (nil, nil) for any id, which is the
	// "not a known user or service account" fallthrough — preserves existing
	// test behavior for every test that doesn't care about the human-only
	// group-membership check. Tests exercising that check construct the
	// usecase directly with a populated fakeUserRepo/fakeServiceAccountRepo.
	// usr_1 and usr_2 are active users of tn_1: membership calls check that
	// the user belongs to the caller's tenant.
	users := newFakeUserRepo()
	users.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateActive}
	users.users["usr_2"] = &user.User{ID: "usr_2", TenantID: "tn_1", Status: user.UserStateActive}
	return NewAuthorizationUsecase(roleRepo, permRepo, policyRepo, groupRepo, users, newFakeServiceAccountRepo(), outbox, &fakeTxManager{})
}

var hmacKey = []byte("test-signing-key")

func TestAuthorizationUsecase_CreateRole(t *testing.T) {
	t.Run("creates a role and writes outbox event", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), outbox)

		err := uc.CreateRole(context.Background(), "role_1", "tn_1", "admin", "administrator role")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := roleRepo.GetByID(context.Background(), "role_1")
		if stored == nil {
			t.Fatalf("expected role to be persisted")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "RoleCreated" {
			t.Errorf("expected RoleCreated outbox event")
		}
	})

	t.Run("invalid role is rejected before persistence", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), outbox)

		err := uc.CreateRole(context.Background(), "role_1", "tn_1", "", "no name")
		if err == nil {
			t.Fatalf("expected error for missing role name")
		}
		if len(roleRepo.roles) != 0 {
			t.Errorf("expected no role persisted on validation failure")
		}
	})
}

func TestAuthorizationUsecase_CreatePermission(t *testing.T) {
	t.Run("creates a permission and writes outbox event", func(t *testing.T) {
		permRepo := newFakePermissionRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), permRepo, newFakeAccessPolicyRepo(), newFakeGroupRepo(), outbox)

		err := uc.CreatePermission(context.Background(), "perm_1", "read-invoices", "billing:invoice:read", "*")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "PermissionCreated" {
			t.Errorf("expected PermissionCreated outbox event")
		}
	})

	t.Run("invalid action format is rejected", func(t *testing.T) {
		permRepo := newFakePermissionRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), permRepo, newFakeAccessPolicyRepo(), newFakeGroupRepo(), outbox)

		err := uc.CreatePermission(context.Background(), "perm_1", "read-invoices", "not-namespaced", "*")
		if err != authorization.ErrInvalidActionFormat {
			t.Fatalf("expected ErrInvalidActionFormat, got %v", err)
		}
	})
}

func TestAuthorizationUsecase_CreateAndUpdatePolicy(t *testing.T) {
	rule := authorization.PolicyRule{Effect: "allow", ActionPattern: "billing:invoice:read", ResourcePattern: "*"}

	t.Run("creates a signed policy", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), outbox)

		err := uc.CreatePolicy(context.Background(), "pol_1", "tn_1", "billing-read", "User", "usr_1", []authorization.PolicyRule{rule}, hmacKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := policyRepo.GetByID(context.Background(), "pol_1")
		if stored == nil || stored.Signature == "" {
			t.Fatalf("expected policy to be persisted and signed")
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "PolicyPublished" {
			t.Errorf("expected PolicyPublished outbox event")
		}
	})

	t.Run("invalid subject type is rejected before persistence", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), outbox)

		err := uc.CreatePolicy(context.Background(), "pol_1", "tn_1", "billing-read", "Robot", "usr_1", []authorization.PolicyRule{rule}, hmacKey)
		if err != authorization.ErrInvalidPolicySubj {
			t.Fatalf("expected ErrInvalidPolicySubj, got %v", err)
		}
		if len(policyRepo.policies) != 0 {
			t.Errorf("expected no policy persisted on validation failure")
		}
	})

	t.Run("updates policy rules and re-signs", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.policies["pol_1"] = &authorization.AccessPolicy{
			ID: "pol_1", TenantID: "tn_1", Name: "billing-read", SubjectType: "User", SubjectID: "usr_1",
			Rules: []authorization.PolicyRule{rule},
		}
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), outbox)

		newRules := []authorization.PolicyRule{rule, {Effect: "allow", ActionPattern: "billing:invoice:write", ResourcePattern: "*"}}
		err := uc.UpdatePolicy(context.Background(), "pol_1", newRules, hmacKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := policyRepo.GetByID(context.Background(), "pol_1")
		if len(stored.Rules) != 2 {
			t.Errorf("expected 2 rules after update, got %d", len(stored.Rules))
		}
		if err := stored.Verify(hmacKey); err != nil {
			t.Errorf("expected updated policy to verify: %v", err)
		}
	})

	t.Run("errors updating a policy that does not exist", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), &fakeOutboxRepo{})

		err := uc.UpdatePolicy(context.Background(), "does_not_exist", []authorization.PolicyRule{rule}, hmacKey)
		if err == nil {
			t.Fatalf("expected error for missing policy")
		}
	})
}

func TestAuthorizationUsecase_HasWildcardAccess(t *testing.T) {
	t.Run("detects a wildcard allow policy", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.policies["pol_1"] = &authorization.AccessPolicy{
			ID: "pol_1", TenantID: "tn_1", SubjectType: "User", SubjectID: "usr_1",
			Rules: []authorization.PolicyRule{{Effect: "allow", ActionPattern: "*", ResourcePattern: "*"}},
		}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), &fakeOutboxRepo{})

		has, err := uc.HasWildcardAccess(context.Background(), "tn_1", "User", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !has {
			t.Errorf("expected wildcard access to be detected")
		}
	})

	t.Run("returns false for a scoped policy", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.policies["pol_1"] = &authorization.AccessPolicy{
			ID: "pol_1", TenantID: "tn_1", SubjectType: "User", SubjectID: "usr_1",
			Rules: []authorization.PolicyRule{{Effect: "allow", ActionPattern: "billing:invoice:read", ResourcePattern: "*"}},
		}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), &fakeOutboxRepo{})

		has, err := uc.HasWildcardAccess(context.Background(), "tn_1", "User", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if has {
			t.Errorf("expected no wildcard access for scoped policy")
		}
	})
}

func TestAuthorizationUsecase_GetEffectivePermissions(t *testing.T) {
	t.Run("aggregates direct, group, and role policies", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		roleRepo.members["role_1"] = []string{"usr_1"}
		groupRepo := newFakeGroupRepo()
		groupRepo.members["grp_1"] = []string{"usr_1"}
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.policies["direct"] = &authorization.AccessPolicy{
			ID: "direct", TenantID: "tn_1", SubjectType: "User", SubjectID: "usr_1",
			Rules: []authorization.PolicyRule{{ActionPattern: "a:b:c"}},
		}
		policyRepo.policies["group"] = &authorization.AccessPolicy{
			ID: "group", TenantID: "tn_1", SubjectType: "Group", SubjectID: "grp_1",
			Rules: []authorization.PolicyRule{{ActionPattern: "d:e:f"}},
		}
		policyRepo.policies["role"] = &authorization.AccessPolicy{
			ID: "role", TenantID: "tn_1", SubjectType: "Role", SubjectID: "role_1",
			Rules: []authorization.PolicyRule{{ActionPattern: "g:h:i"}},
		}
		uc := newUsecase(roleRepo, newFakePermissionRepo(), policyRepo, groupRepo, &fakeOutboxRepo{})

		rules, err := uc.GetEffectivePermissions(context.Background(), "tn_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(rules) != 3 {
			t.Fatalf("expected 3 aggregated rules, got %d", len(rules))
		}
	})

	t.Run("propagates repository failure", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.getBySubErr = errors.New("db down")
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), &fakeOutboxRepo{})

		_, err := uc.GetEffectivePermissions(context.Background(), "tn_1", "usr_1")
		if err == nil {
			t.Fatalf("expected error from repository failure")
		}
	})
}

func TestAuthorizationUsecase_SetRolePermissions(t *testing.T) {
	rule := authorization.PolicyRule{Effect: "allow", ActionPattern: "billing:invoice:read", ResourcePattern: "*"}

	t.Run("creates a new policy when none exists for the role", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), outbox)

		err := uc.SetRolePermissions(context.Background(), "tn_1", "role_1", "admin", []authorization.PolicyRule{rule}, hmacKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(policyRepo.policies) != 1 {
			t.Fatalf("expected 1 policy created, got %d", len(policyRepo.policies))
		}
	})

	t.Run("updates the existing policy bound to the role", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.policies["existing"] = &authorization.AccessPolicy{
			ID: "existing", TenantID: "tn_1", SubjectType: "Role", SubjectID: "role_1",
			Rules: []authorization.PolicyRule{rule},
		}
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), outbox)

		newRules := []authorization.PolicyRule{rule, rule}
		err := uc.SetRolePermissions(context.Background(), "tn_1", "role_1", "admin", newRules, hmacKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(policyRepo.policies) != 1 {
			t.Fatalf("expected still only 1 policy (updated not duplicated), got %d", len(policyRepo.policies))
		}
		stored, _ := policyRepo.GetByID(context.Background(), "existing")
		if len(stored.Rules) != 2 {
			t.Errorf("expected 2 rules after update, got %d", len(stored.Rules))
		}
	})
}

func TestAuthorizationUsecase_AssignAndRemoveRoleFromUser(t *testing.T) {
	t.Run("assigns role to user and writes outbox event", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		roleRepo.roles["role_1"] = &authorization.Role{ID: "role_1", TenantID: "tn_1", Name: "admin"}
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), outbox)

		err := uc.AssignRoleToUser(context.Background(), "tn_1", "role_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		members, _ := roleRepo.GetMembers(context.Background(), "role_1")
		if len(members) != 1 || members[0] != "usr_1" {
			t.Errorf("expected usr_1 to be a member, got %v", members)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "RoleMemberAdded" {
			t.Errorf("expected RoleMemberAdded outbox event")
		}
	})

	t.Run("errors assigning a role that does not exist", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		uc := newUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), &fakeOutboxRepo{})

		err := uc.AssignRoleToUser(context.Background(), "tn_1", "does_not_exist", "usr_1")
		if err == nil {
			t.Fatalf("expected error for missing role")
		}
	})

	t.Run("removes role from user and writes outbox event", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		roleRepo.roles["role_1"] = &authorization.Role{ID: "role_1", TenantID: "tn_1", Name: "admin"}
		roleRepo.members["role_1"] = []string{"usr_1"}
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), outbox)

		err := uc.RemoveRoleFromUser(context.Background(), "tn_1", "role_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		members, _ := roleRepo.GetMembers(context.Background(), "role_1")
		if len(members) != 0 {
			t.Errorf("expected no members after removal, got %v", members)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "RoleMemberRemoved" {
			t.Errorf("expected RoleMemberRemoved outbox event")
		}
	})
}

func TestAuthorizationUsecase_GetUserRoleNames(t *testing.T) {
	t.Run("returns names of roles scoped to tenant", func(t *testing.T) {
		roleRepo := newFakeRoleRepo()
		roleRepo.roles["role_1"] = &authorization.Role{ID: "role_1", TenantID: "tn_1", Name: "admin"}
		roleRepo.roles["role_2"] = &authorization.Role{ID: "role_2", TenantID: "tn_2", Name: "other-tenant-role"}
		roleRepo.members["role_1"] = []string{"usr_1"}
		roleRepo.members["role_2"] = []string{"usr_1"}
		uc := newUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), &fakeOutboxRepo{})

		names, err := uc.GetUserRoleNames(context.Background(), "tn_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(names) != 1 || names[0] != "admin" {
			t.Errorf("expected only tenant-scoped role name, got %v", names)
		}
	})
}

func TestAuthorizationUsecase_GetUserGroupNames(t *testing.T) {
	t.Run("returns only the tenant's groups the user is in", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "billing-ops"}
		groupRepo.groups["grp_2"] = &authorization.Group{ID: "grp_2", TenantID: "tn_2", Name: "other-tenant-group"}
		groupRepo.groups["grp_3"] = &authorization.Group{ID: "grp_3", TenantID: "tn_1", Name: "not-a-member"}
		groupRepo.members["grp_1"] = []string{"usr_1"}
		groupRepo.members["grp_2"] = []string{"usr_1"}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, &fakeOutboxRepo{})

		names, err := uc.GetUserGroupNames(context.Background(), "tn_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(names) != 1 || names[0] != "billing-ops" {
			t.Errorf("expected [billing-ops], got %v", names)
		}
	})

	t.Run("user in no groups gets none", func(t *testing.T) {
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), newFakeGroupRepo(), &fakeOutboxRepo{})
		names, err := uc.GetUserGroupNames(context.Background(), "tn_1", "usr_1")
		if err != nil || len(names) != 0 {
			t.Errorf("expected no groups, got %v (err %v)", names, err)
		}
	})
}

func TestAuthorizationUsecase_AddAndRemoveGroupMember(t *testing.T) {
	t.Run("adds a member to a group and writes outbox event", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, outbox)

		err := uc.AddGroupMember(context.Background(), "tn_1", "grp_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "GroupMemberAdded" {
			t.Errorf("expected GroupMemberAdded outbox event")
		}
	})

	t.Run("errors adding member to a group that does not exist", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, &fakeOutboxRepo{})

		err := uc.AddGroupMember(context.Background(), "tn_1", "does_not_exist", "usr_1")
		if err == nil {
			t.Fatalf("expected error for missing group")
		}
	})

	t.Run("removes a member from a group and writes outbox event", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}
		groupRepo.members["grp_1"] = []string{"usr_1"}
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, outbox)

		err := uc.RemoveGroupMember(context.Background(), "tn_1", "grp_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		ids, _ := groupRepo.GetUserGroupIDs(context.Background(), "usr_1")
		if len(ids) != 0 {
			t.Errorf("expected no group membership after removal, got %v", ids)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "GroupMemberRemoved" {
			t.Errorf("expected GroupMemberRemoved outbox event")
		}
	})

	t.Run("rejects adding a ServiceAccount id as a group member", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}
		userRepo := newFakeUserRepo() // sa_1 is not a known user
		saRepo := newFakeServiceAccountRepo()
		saRepo.accounts["sa_1"] = &user.ServiceAccount{ID: "sa_1", TenantID: "tn_1", Status: user.SAStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewAuthorizationUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, userRepo, saRepo, outbox, &fakeTxManager{})

		err := uc.AddGroupMember(context.Background(), "tn_1", "grp_1", "sa_1")
		if !errors.Is(err, authorization.ErrGroupHumanOnly) {
			t.Fatalf("expected ErrGroupHumanOnly, got %v", err)
		}
		if len(groupRepo.members["grp_1"]) != 0 {
			t.Errorf("expected no member persisted, got %v", groupRepo.members["grp_1"])
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event when rejecting a service account")
		}
	})

	t.Run("accepts a human user with an active status", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}
		userRepo := newFakeUserRepo()
		userRepo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewAuthorizationUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, userRepo, newFakeServiceAccountRepo(), outbox, &fakeTxManager{})

		err := uc.AddGroupMember(context.Background(), "tn_1", "grp_1", "usr_1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(groupRepo.members["grp_1"]) != 1 {
			t.Errorf("expected member persisted, got %v", groupRepo.members["grp_1"])
		}
	})

	t.Run("rejects a terminated human user", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}
		userRepo := newFakeUserRepo()
		userRepo.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateTerminated}
		outbox := &fakeOutboxRepo{}
		uc := NewAuthorizationUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, userRepo, newFakeServiceAccountRepo(), outbox, &fakeTxManager{})

		err := uc.AddGroupMember(context.Background(), "tn_1", "grp_1", "usr_1")
		if err == nil {
			t.Fatalf("expected error for a terminated user")
		}
		if len(groupRepo.members["grp_1"]) != 0 {
			t.Errorf("expected no member persisted for a terminated user")
		}
	})
}

func TestAuthorizationUsecase_CreateGroup(t *testing.T) {
	t.Run("creates a group and writes outbox event", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, outbox)

		err := uc.CreateGroup(context.Background(), "grp_1", "tn_1", "order_managers")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		stored, _ := groupRepo.GetByID(context.Background(), "grp_1")
		if stored == nil || stored.Name != "order_managers" {
			t.Fatalf("expected group persisted with name order_managers, got %+v", stored)
		}
		if len(outbox.messages) != 1 || outbox.messages[0].EventType != "GroupCreated" {
			t.Errorf("expected GroupCreated outbox event")
		}
	})

	t.Run("invalid group is rejected before persistence", func(t *testing.T) {
		groupRepo := newFakeGroupRepo()
		outbox := &fakeOutboxRepo{}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, outbox)

		err := uc.CreateGroup(context.Background(), "grp_1", "tn_1", "")
		if err == nil {
			t.Fatalf("expected error for missing group name")
		}
		if len(groupRepo.groups) != 0 {
			t.Errorf("expected no group persisted on validation failure")
		}
		if len(outbox.messages) != 0 {
			t.Errorf("expected no outbox event on validation failure")
		}
	})
}

func TestAuthorizationUsecase_ListGroups(t *testing.T) {
	groupRepo := newFakeGroupRepo()
	groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "order_managers"}
	groupRepo.groups["grp_2"] = &authorization.Group{ID: "grp_2", TenantID: "tn_2", Name: "other_tenant_group"}
	uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, &fakeOutboxRepo{})

	groups, err := uc.ListGroups(context.Background(), "tn_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(groups) != 1 || groups[0].ID != "grp_1" {
		t.Fatalf("expected only tn_1's group, got %+v", groups)
	}
}

func TestAuthorizationUsecase_GetGroupMembers(t *testing.T) {
	groupRepo := newFakeGroupRepo()
	groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}
	groupRepo.members["grp_1"] = []string{"usr_1", "usr_2"}
	uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, &fakeOutboxRepo{})

	members, err := uc.GetGroupMembers(context.Background(), "tn_1", "grp_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(members))
	}
}

func TestAuthorizationUsecase_SetAndGetGroupPermissions(t *testing.T) {
	rule := authorization.PolicyRule{Effect: "allow", ActionPattern: "order:*", ResourcePattern: "*"}

	t.Run("creates a new policy when none exists for the group", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), &fakeOutboxRepo{})

		err := uc.SetGroupPermissions(context.Background(), "tn_1", "grp_1", "order_managers", []authorization.PolicyRule{rule}, hmacKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(policyRepo.policies) != 1 {
			t.Fatalf("expected 1 policy created, got %d", len(policyRepo.policies))
		}

		rules, err := uc.GetGroupPermissions(context.Background(), "tn_1", "grp_1")
		if err != nil {
			t.Fatalf("unexpected error fetching permissions: %v", err)
		}
		if len(rules) != 1 || rules[0].ActionPattern != "order:*" {
			t.Fatalf("expected 1 rule with action_pattern order:*, got %+v", rules)
		}
	})

	t.Run("updates the existing policy bound to the group instead of duplicating it", func(t *testing.T) {
		policyRepo := newFakeAccessPolicyRepo()
		policyRepo.policies["existing"] = &authorization.AccessPolicy{
			ID: "existing", TenantID: "tn_1", SubjectType: "Group", SubjectID: "grp_1",
			Rules: []authorization.PolicyRule{rule},
		}
		uc := newUsecase(newFakeRoleRepo(), newFakePermissionRepo(), policyRepo, newFakeGroupRepo(), &fakeOutboxRepo{})

		err := uc.SetGroupPermissions(context.Background(), "tn_1", "grp_1", "order_managers", []authorization.PolicyRule{rule, rule}, hmacKey)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(policyRepo.policies) != 1 {
			t.Fatalf("expected still only 1 policy (updated not duplicated), got %d", len(policyRepo.policies))
		}
	})
}

// A3: membership calls must not reach a role, group or user of another
// tenant, and must answer exactly as if it did not exist.
func TestMembershipIsTenantScoped(t *testing.T) {
	setup := func() (AuthorizationUsecase, *fakeRoleRepo, *fakeGroupRepo, *fakeOutboxRepo) {
		roleRepo := newFakeRoleRepo()
		roleRepo.roles["role_other"] = &authorization.Role{ID: "role_other", TenantID: "tn_2", Name: "admin"}
		roleRepo.roles["role_1"] = &authorization.Role{ID: "role_1", TenantID: "tn_1", Name: "ops"}
		roleRepo.members["role_other"] = []string{"usr_9"}
		groupRepo := newFakeGroupRepo()
		groupRepo.groups["grp_other"] = &authorization.Group{ID: "grp_other", TenantID: "tn_2", Name: "admins"}
		groupRepo.groups["grp_1"] = &authorization.Group{ID: "grp_1", TenantID: "tn_1", Name: "ops"}
		groupRepo.members["grp_other"] = []string{"usr_9"}
		users := newFakeUserRepo()
		users.users["usr_1"] = &user.User{ID: "usr_1", TenantID: "tn_1", Status: user.UserStateActive}
		users.users["usr_9"] = &user.User{ID: "usr_9", TenantID: "tn_2", Status: user.UserStateActive}
		outbox := &fakeOutboxRepo{}
		uc := NewAuthorizationUsecase(roleRepo, newFakePermissionRepo(), newFakeAccessPolicyRepo(), groupRepo, users, newFakeServiceAccountRepo(), outbox, &fakeTxManager{})
		return uc, roleRepo, groupRepo, outbox
	}
	ctx := context.Background()

	t.Run("roles of another tenant look missing", func(t *testing.T) {
		uc, roleRepo, _, outbox := setup()
		if err := uc.AssignRoleToUser(ctx, "tn_1", "role_other", "usr_1"); !errors.Is(err, authorization.ErrRoleNotFound) {
			t.Errorf("assign: got %v, want ErrRoleNotFound", err)
		}
		if _, err := uc.GetRoleMembers(ctx, "tn_1", "role_other"); !errors.Is(err, authorization.ErrRoleNotFound) {
			t.Errorf("list: got %v, want ErrRoleNotFound", err)
		}
		if err := uc.RemoveRoleFromUser(ctx, "tn_1", "role_other", "usr_9"); !errors.Is(err, authorization.ErrRoleNotFound) {
			t.Errorf("remove: got %v, want ErrRoleNotFound", err)
		}
		if got := roleRepo.members["role_other"]; len(got) != 1 || got[0] != "usr_9" {
			t.Errorf("other tenant's role members changed: %v", got)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("events written for refused calls: %d", len(outbox.messages))
		}
	})

	t.Run("groups of another tenant look missing", func(t *testing.T) {
		uc, _, groupRepo, outbox := setup()
		if err := uc.AddGroupMember(ctx, "tn_1", "grp_other", "usr_1"); !errors.Is(err, authorization.ErrGroupNotFound) {
			t.Errorf("add: got %v, want ErrGroupNotFound", err)
		}
		if _, err := uc.GetGroupMembers(ctx, "tn_1", "grp_other"); !errors.Is(err, authorization.ErrGroupNotFound) {
			t.Errorf("list: got %v, want ErrGroupNotFound", err)
		}
		if err := uc.RemoveGroupMember(ctx, "tn_1", "grp_other", "usr_9"); !errors.Is(err, authorization.ErrGroupNotFound) {
			t.Errorf("remove: got %v, want ErrGroupNotFound", err)
		}
		if got := groupRepo.members["grp_other"]; len(got) != 1 {
			t.Errorf("other tenant's group members changed: %v", got)
		}
		if len(outbox.messages) != 0 {
			t.Errorf("events written for refused calls: %d", len(outbox.messages))
		}
	})

	t.Run("a user of another tenant cannot be added to my role or group", func(t *testing.T) {
		uc, roleRepo, groupRepo, _ := setup()
		if err := uc.AssignRoleToUser(ctx, "tn_1", "role_1", "usr_9"); !errors.Is(err, authorization.ErrMemberNotFound) {
			t.Errorf("assign: got %v, want ErrMemberNotFound", err)
		}
		if err := uc.AddGroupMember(ctx, "tn_1", "grp_1", "usr_9"); !errors.Is(err, authorization.ErrMemberNotFound) {
			t.Errorf("add: got %v, want ErrMemberNotFound", err)
		}
		if err := uc.AddGroupMember(ctx, "tn_1", "grp_1", "nobody"); !errors.Is(err, authorization.ErrMemberNotFound) {
			t.Errorf("add unknown id: got %v, want ErrMemberNotFound", err)
		}
		if len(roleRepo.members["role_1"]) != 0 || len(groupRepo.members["grp_1"]) != 0 {
			t.Errorf("cross-tenant member persisted")
		}
	})

	t.Run("an empty tenant is refused", func(t *testing.T) {
		uc, _, _, _ := setup()
		if _, err := uc.GetRoleMembers(ctx, "", "role_1"); !errors.Is(err, authorization.ErrRoleNotFound) {
			t.Errorf("got %v, want ErrRoleNotFound", err)
		}
	})
}
