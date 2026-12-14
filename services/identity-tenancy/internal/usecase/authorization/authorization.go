package authorization

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/user"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

func newPolicyID() string {
	return uuid.New().String()
}

type AuthorizationUsecase interface {
	CreateRole(ctx context.Context, id, tenantID, name, description string) error
	CreatePermission(ctx context.Context, id, name, action, pattern string) error
	// ListPermissions returns the full permission catalog (global reference
	// data, not tenant-scoped) grouped/ordered by group_label — this is what
	// powers the role-permission picker so an admin can grant real,
	// fine-grained actions instead of hand-typed wildcard strings.
	ListPermissions(ctx context.Context) ([]authorization.Permission, error)
	CreatePolicy(ctx context.Context, id, tenantID, name, subjectType, subjectID string, rules []authorization.PolicyRule, hmacKey []byte) error
	UpdatePolicy(ctx context.Context, id string, rules []authorization.PolicyRule, hmacKey []byte) error
	// CreateGroup creates a new tenant-scoped group. Groups may only ever
	// contain human Users (ZN authorization.ErrGroupHumanOnly) — see
	// AddGroupMember.
	CreateGroup(ctx context.Context, id, tenantID, name string) error
	ListGroups(ctx context.Context, tenantID string) ([]authorization.Group, error)
	// Group and role membership calls are tenant-scoped: the group/role (and,
	// when adding, the user) must belong to tenantID, otherwise they fail
	// with ErrGroupNotFound / ErrRoleNotFound / ErrMemberNotFound.
	AddGroupMember(ctx context.Context, tenantID, groupID, userID string) error
	RemoveGroupMember(ctx context.Context, tenantID, groupID, userID string) error
	GetGroupMembers(ctx context.Context, tenantID, groupID string) ([]string, error)
	// GetGroupPermissions / SetGroupPermissions mirror GetRolePermissions /
	// SetRolePermissions — a group's access grant is an AccessPolicy bound
	// to subject_type="Group".
	GetGroupPermissions(ctx context.Context, tenantID, groupID string) ([]authorization.PolicyRule, error)
	SetGroupPermissions(ctx context.Context, tenantID, groupID, groupName string, rules []authorization.PolicyRule, hmacKey []byte) error
	// HasWildcardAccess reports whether the subject holds an allow policy
	// granting action_pattern="*" + resource_pattern="*" (e.g. the bootstrap
	// super-admin's policy — see internal/bootstrap/superadmin.go). Used at
	// JWT-issuance time to decide whether to emit the role_platform_admin
	// claim, which every service's RequireScope treats as a full bypass.
	HasWildcardAccess(ctx context.Context, tenantID, subjectType, subjectID string) (bool, error)
	// GetEffectivePermissions resolves every allow/deny rule that applies to a
	// user: policies bound directly to their user id, plus policies bound to
	// every group and role they belong to. This is what powers permission-aware
	// UI (GET /v1/me) — the frontend renders/hides nav sections from this list
	// rather than trusting a coarse role name alone.
	GetEffectivePermissions(ctx context.Context, tenantID, userID string) ([]authorization.PolicyRule, error)

	ListRoles(ctx context.Context, tenantID string) ([]authorization.Role, error)
	// GetRolePermissions returns the rules of the AccessPolicy currently bound
	// to this role (empty if none has been set yet).
	GetRolePermissions(ctx context.Context, tenantID, roleID string) ([]authorization.PolicyRule, error)
	// SetRolePermissions replaces the role's entire permission grant in one
	// call (upsert: updates the existing policy bound to this role, or creates
	// one on first use) — the tenant-facing permission picker always sends
	// the full checked set, not a diff.
	SetRolePermissions(ctx context.Context, tenantID, roleID, roleName string, rules []authorization.PolicyRule, hmacKey []byte) error
	AssignRoleToUser(ctx context.Context, tenantID, roleID, userID string) error
	RemoveRoleFromUser(ctx context.Context, tenantID, roleID, userID string) error
	GetRoleMembers(ctx context.Context, tenantID, roleID string) ([]string, error)
	// GetUserRoleNames returns the names of the roles (scoped to tenantID)
	// this user is a member of. Used at JWT-issuance time — see deriveRoles
	// in delivery/http/handlers.go — so a non-wildcard user's token carries
	// their real assigned role names instead of a blanket admin claim.
	GetUserRoleNames(ctx context.Context, tenantID, userID string) ([]string, error)
	// GetUserGroupNames returns the names of the groups (scoped to tenantID)
	// the user belongs to. Used for the access token's groups claim.
	GetUserGroupNames(ctx context.Context, tenantID, userID string) ([]string, error)
}

type authorizationUsecase struct {
	roleRepo   authorization.RoleRepository
	permRepo   authorization.PermissionRepository
	policyRepo authorization.AccessPolicyRepository
	groupRepo  authorization.GroupRepository
	userRepo   user.UserRepository
	saRepo     user.ServiceAccountRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewAuthorizationUsecase(
	roleRepo authorization.RoleRepository,
	permRepo authorization.PermissionRepository,
	policyRepo authorization.AccessPolicyRepository,
	groupRepo authorization.GroupRepository,
	userRepo user.UserRepository,
	saRepo user.ServiceAccountRepository,
	outboxRepo audit.OutboxRepository,
	txManager postgres.TxManager,
) AuthorizationUsecase {
	return &authorizationUsecase{
		roleRepo:   roleRepo,
		permRepo:   permRepo,
		policyRepo: policyRepo,
		groupRepo:  groupRepo,
		userRepo:   userRepo,
		saRepo:     saRepo,
		outboxRepo: outboxRepo,
		txManager:  txManager,
	}
}

func (u *authorizationUsecase) CreateRole(ctx context.Context, id, tenantID, name, description string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		role := &authorization.Role{
			ID:          id,
			TenantID:    tenantID,
			Name:        name,
			Description: description,
			Version:     1,
		}

		err := role.Validate()
		if err != nil {
			return err
		}
		if authorization.IsReservedRoleName(role.Name) {
			return authorization.ErrReservedRoleName
		}

		err = u.roleRepo.Create(ctx, role)
		if err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:  role.ID,
			TenantID:  role.TenantID,
			EventType: "RoleCreated",
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Role",
			AggregateID:   role.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *authorizationUsecase) CreatePermission(ctx context.Context, id, name, action, pattern string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		perm := &authorization.Permission{
			ID:              id,
			Name:            name,
			Action:          action,
			ResourcePattern: pattern,
		}

		err := perm.Validate()
		if err != nil {
			return err
		}

		err = u.permRepo.Create(ctx, perm)
		if err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:  perm.ID,
			EventType: "PermissionCreated",
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Permission",
			AggregateID:   perm.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *authorizationUsecase) ListPermissions(ctx context.Context) ([]authorization.Permission, error) {
	return u.permRepo.List(ctx)
}

func (u *authorizationUsecase) CreatePolicy(
	ctx context.Context,
	id, tenantID, name, subjectType, subjectID string,
	rules []authorization.PolicyRule,
	hmacKey []byte,
) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		policy := &authorization.AccessPolicy{
			ID:          id,
			TenantID:    tenantID,
			Name:        name,
			SubjectType: subjectType,
			SubjectID:   subjectID,
			Rules:       rules,
		}

		event, err := policy.Publish(hmacKey)
		if err != nil {
			return err
		}

		err = u.policyRepo.Create(ctx, policy)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "AccessPolicy",
			AggregateID:   policy.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *authorizationUsecase) UpdatePolicy(
	ctx context.Context,
	id string,
	rules []authorization.PolicyRule,
	hmacKey []byte,
) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		policy, err := u.policyRepo.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if policy == nil {
			return errors.New("access policy not found")
		}

		// Update rules and sign symmetrically
		policy.Rules = rules
		event, err := policy.Publish(hmacKey)
		if err != nil {
			return err
		}

		err = u.policyRepo.Update(ctx, policy)
		if err != nil {
			return err
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "AccessPolicy",
			AggregateID:   policy.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *authorizationUsecase) HasWildcardAccess(ctx context.Context, tenantID, subjectType, subjectID string) (bool, error) {
	policies, err := u.policyRepo.GetBySubject(ctx, tenantID, subjectType, subjectID)
	if err != nil {
		return false, err
	}
	for _, p := range policies {
		for _, rule := range p.Rules {
			if rule.Effect == "allow" && rule.ActionPattern == "*" && rule.ResourcePattern == "*" {
				return true, nil
			}
		}
	}
	return false, nil
}

func (u *authorizationUsecase) GetEffectivePermissions(ctx context.Context, tenantID, userID string) ([]authorization.PolicyRule, error) {
	var rules []authorization.PolicyRule

	directPolicies, err := u.policyRepo.GetBySubject(ctx, tenantID, "User", userID)
	if err != nil {
		return nil, err
	}
	for _, p := range directPolicies {
		rules = append(rules, p.Rules...)
	}

	groupIDs, err := u.groupRepo.GetUserGroupIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, groupID := range groupIDs {
		groupPolicies, err := u.policyRepo.GetBySubject(ctx, tenantID, "Group", groupID)
		if err != nil {
			return nil, err
		}
		for _, p := range groupPolicies {
			rules = append(rules, p.Rules...)
		}
	}

	roleIDs, err := u.roleRepo.GetUserRoleIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, roleID := range roleIDs {
		rolePolicies, err := u.policyRepo.GetBySubject(ctx, tenantID, "Role", roleID)
		if err != nil {
			return nil, err
		}
		for _, p := range rolePolicies {
			rules = append(rules, p.Rules...)
		}
	}

	return rules, nil
}

func (u *authorizationUsecase) ListRoles(ctx context.Context, tenantID string) ([]authorization.Role, error) {
	return u.roleRepo.List(ctx, tenantID)
}

func (u *authorizationUsecase) GetRolePermissions(ctx context.Context, tenantID, roleID string) ([]authorization.PolicyRule, error) {
	policies, err := u.policyRepo.GetBySubject(ctx, tenantID, "Role", roleID)
	if err != nil {
		return nil, err
	}
	var rules []authorization.PolicyRule
	for _, p := range policies {
		rules = append(rules, p.Rules...)
	}
	return rules, nil
}

func (u *authorizationUsecase) SetRolePermissions(ctx context.Context, tenantID, roleID, roleName string, rules []authorization.PolicyRule, hmacKey []byte) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		// Serializes concurrent callers for this exact role so the
		// check-then-act below can't race: without this, two concurrent
		// requests could both see "no policy yet" and both create one,
		// silently duplicating rather than replacing the role's grant.
		if err := u.policyRepo.Lock(ctx, tenantID, "Role", roleID); err != nil {
			return err
		}

		existing, err := u.policyRepo.GetBySubject(ctx, tenantID, "Role", roleID)
		if err != nil {
			return err
		}
		if len(existing) > 0 {
			return u.UpdatePolicy(ctx, existing[0].ID, rules, hmacKey)
		}
		return u.CreatePolicy(ctx, newPolicyID(), tenantID, "Role-"+roleName, "Role", roleID, rules, hmacKey)
	})
}

// tenantRole loads a role and confirms it belongs to tenantID. A role in
// another tenant is reported as ErrRoleNotFound, same as a missing one.
func (u *authorizationUsecase) tenantRole(ctx context.Context, tenantID, roleID string) (*authorization.Role, error) {
	role, err := u.roleRepo.GetByID(ctx, roleID)
	if err != nil {
		return nil, err
	}
	if role == nil || tenantID == "" || role.TenantID != tenantID {
		return nil, authorization.ErrRoleNotFound
	}
	return role, nil
}

// tenantGroup loads a group and confirms it belongs to tenantID. A group in
// another tenant is reported as ErrGroupNotFound, same as a missing one.
func (u *authorizationUsecase) tenantGroup(ctx context.Context, tenantID, groupID string) (*authorization.Group, error) {
	g, err := u.groupRepo.GetByID(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if g == nil || tenantID == "" || g.TenantID != tenantID {
		return nil, authorization.ErrGroupNotFound
	}
	return g, nil
}

func (u *authorizationUsecase) AssignRoleToUser(ctx context.Context, tenantID, roleID, userID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		role, err := u.tenantRole(ctx, tenantID, roleID)
		if err != nil {
			return err
		}

		usr, err := u.userRepo.GetByID(ctx, userID)
		if err != nil {
			return err
		}
		if usr == nil || usr.TenantID != tenantID {
			return authorization.ErrMemberNotFound
		}

		if err := u.roleRepo.AddMember(ctx, roleID, userID); err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:    roleID,
			TenantID:    role.TenantID,
			SubjectID:   userID,
			SubjectType: "User",
			EventType:   "RoleMemberAdded",
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &audit.Outbox{
			AggregateType: "Role",
			AggregateID:   roleID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *authorizationUsecase) RemoveRoleFromUser(ctx context.Context, tenantID, roleID, userID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		role, err := u.tenantRole(ctx, tenantID, roleID)
		if err != nil {
			return err
		}

		if err := u.roleRepo.RemoveMember(ctx, roleID, userID); err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:    roleID,
			TenantID:    role.TenantID,
			SubjectID:   userID,
			SubjectType: "User",
			EventType:   "RoleMemberRemoved",
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &audit.Outbox{
			AggregateType: "Role",
			AggregateID:   roleID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *authorizationUsecase) GetRoleMembers(ctx context.Context, tenantID, roleID string) ([]string, error) {
	if _, err := u.tenantRole(ctx, tenantID, roleID); err != nil {
		return nil, err
	}
	return u.roleRepo.GetMembers(ctx, roleID)
}

func (u *authorizationUsecase) GetUserRoleNames(ctx context.Context, tenantID, userID string) ([]string, error) {
	roleIDs, err := u.roleRepo.GetUserRoleIDs(ctx, userID)
	if err != nil {
		return nil, err
	}

	var names []string
	for _, roleID := range roleIDs {
		role, err := u.roleRepo.GetByID(ctx, roleID)
		if err != nil {
			return nil, err
		}
		if role != nil && role.TenantID == tenantID {
			names = append(names, role.Name)
		}
	}
	return names, nil
}

func (u *authorizationUsecase) CreateGroup(ctx context.Context, id, tenantID, name string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		group := &authorization.Group{
			ID:       id,
			TenantID: tenantID,
			Name:     name,
			Version:  1,
		}

		if err := group.Validate(); err != nil {
			return err
		}

		if err := u.groupRepo.Create(ctx, group); err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:  group.ID,
			TenantID:  group.TenantID,
			EventType: "GroupCreated",
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		return u.outboxRepo.Create(ctx, &audit.Outbox{
			AggregateType: "Group",
			AggregateID:   group.ID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		})
	})
}

func (u *authorizationUsecase) ListGroups(ctx context.Context, tenantID string) ([]authorization.Group, error) {
	return u.groupRepo.ListByTenant(ctx, tenantID)
}

func (u *authorizationUsecase) AddGroupMember(ctx context.Context, tenantID, groupID, userID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		g, err := u.tenantGroup(ctx, tenantID, groupID)
		if err != nil {
			return err
		}

		// Groups may only contain human Users (ZN-ADR authorization rule,
		// authorization.ErrGroupHumanOnly) — a ServiceAccount ID must be
		// rejected here rather than silently accepted, since group
		// membership grants the same policy-bound access as any other
		// subject and machine identities should never inherit human-scoped
		// group policies.
		usr, err := u.userRepo.GetByID(ctx, userID)
		if err != nil {
			return err
		}
		if usr == nil {
			sa, saErr := u.saRepo.GetByID(ctx, userID)
			if saErr != nil {
				return saErr
			}
			if sa != nil && sa.TenantID == tenantID {
				return authorization.ErrGroupHumanOnly
			}
			// Neither a user nor a service account of this tenant.
			return authorization.ErrMemberNotFound
		} else if usr.TenantID != tenantID {
			return authorization.ErrMemberNotFound
		} else if err := authorization.NewGroupDomainService().AddUserToGroup(g, usr.Status); err != nil {
			return err
		}

		err = u.groupRepo.AddMember(ctx, groupID, userID)
		if err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:    groupID,
			TenantID:    g.TenantID,
			SubjectID:   userID,
			SubjectType: "User",
			EventType:   "GroupMemberAdded",
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Group",
			AggregateID:   groupID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *authorizationUsecase) RemoveGroupMember(ctx context.Context, tenantID, groupID, userID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		g, err := u.tenantGroup(ctx, tenantID, groupID)
		if err != nil {
			return err
		}

		err = u.groupRepo.RemoveMember(ctx, groupID, userID)
		if err != nil {
			return err
		}

		event := &authorization.AuthorizationEvent{
			PolicyID:    groupID,
			TenantID:    g.TenantID,
			SubjectID:   userID,
			SubjectType: "User",
			EventType:   "GroupMemberRemoved",
		}

		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}

		outboxMsg := &audit.Outbox{
			AggregateType: "Group",
			AggregateID:   groupID,
			EventType:     event.EventType,
			PayloadJSON:   string(payload),
			Status:        "PENDING",
		}

		return u.outboxRepo.Create(ctx, outboxMsg)
	})
}

func (u *authorizationUsecase) GetGroupMembers(ctx context.Context, tenantID, groupID string) ([]string, error) {
	if _, err := u.tenantGroup(ctx, tenantID, groupID); err != nil {
		return nil, err
	}
	return u.groupRepo.GetMembers(ctx, groupID)
}

func (u *authorizationUsecase) GetGroupPermissions(ctx context.Context, tenantID, groupID string) ([]authorization.PolicyRule, error) {
	policies, err := u.policyRepo.GetBySubject(ctx, tenantID, "Group", groupID)
	if err != nil {
		return nil, err
	}
	var rules []authorization.PolicyRule
	for _, p := range policies {
		rules = append(rules, p.Rules...)
	}
	return rules, nil
}

func (u *authorizationUsecase) SetGroupPermissions(ctx context.Context, tenantID, groupID, groupName string, rules []authorization.PolicyRule, hmacKey []byte) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		// See SetRolePermissions's doc comment — same race, same fix.
		if err := u.policyRepo.Lock(ctx, tenantID, "Group", groupID); err != nil {
			return err
		}

		existing, err := u.policyRepo.GetBySubject(ctx, tenantID, "Group", groupID)
		if err != nil {
			return err
		}
		if len(existing) > 0 {
			return u.UpdatePolicy(ctx, existing[0].ID, rules, hmacKey)
		}
		return u.CreatePolicy(ctx, newPolicyID(), tenantID, "Group-"+groupName, "Group", groupID, rules, hmacKey)
	})
}

func (u *authorizationUsecase) GetUserGroupNames(ctx context.Context, tenantID, userID string) ([]string, error) {
	groupIDs, err := u.groupRepo.GetUserGroupIDs(ctx, userID)
	if err != nil {
		return nil, err
	}

	var names []string
	for _, groupID := range groupIDs {
		g, err := u.groupRepo.GetByID(ctx, groupID)
		if err != nil {
			return nil, err
		}
		if g != nil && g.TenantID == tenantID {
			names = append(names, g.Name)
		}
	}
	return names, nil
}
