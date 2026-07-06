package authorization

import (
	"context"
	"encoding/json"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/repository/postgres"
)

type AuthorizationUsecase interface {
	CreateRole(ctx context.Context, id, tenantID, name, description string) error
	CreatePermission(ctx context.Context, id, name, action, pattern string) error
	CreatePolicy(ctx context.Context, id, tenantID, name, subjectType, subjectID string, rules []authorization.PolicyRule, hmacKey []byte) error
	UpdatePolicy(ctx context.Context, id string, rules []authorization.PolicyRule, hmacKey []byte) error
	AddGroupMember(ctx context.Context, groupID, userID string) error
	RemoveGroupMember(ctx context.Context, groupID, userID string) error
	// HasWildcardAccess reports whether the subject holds an allow policy
	// granting action_pattern="*" + resource_pattern="*" (e.g. the bootstrap
	// super-admin's policy — see internal/bootstrap/superadmin.go). Used at
	// JWT-issuance time to decide whether to emit the role_platform_admin
	// claim, which every service's RequireScope treats as a full bypass.
	HasWildcardAccess(ctx context.Context, tenantID, subjectType, subjectID string) (bool, error)
}

type authorizationUsecase struct {
	roleRepo   authorization.RoleRepository
	permRepo   authorization.PermissionRepository
	policyRepo authorization.AccessPolicyRepository
	groupRepo  authorization.GroupRepository
	outboxRepo audit.OutboxRepository
	txManager  postgres.TxManager
}

func NewAuthorizationUsecase(
	roleRepo authorization.RoleRepository,
	permRepo authorization.PermissionRepository,
	policyRepo authorization.AccessPolicyRepository,
	groupRepo authorization.GroupRepository,
	outboxRepo audit.OutboxRepository,
	txManager postgres.TxManager,
) AuthorizationUsecase {
	return &authorizationUsecase{
		roleRepo:   roleRepo,
		permRepo:   permRepo,
		policyRepo: policyRepo,
		groupRepo:  groupRepo,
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

func (u *authorizationUsecase) AddGroupMember(ctx context.Context, groupID, userID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		g, err := u.groupRepo.GetByID(ctx, groupID)
		if err != nil {
			return err
		}
		if g == nil {
			return errors.New("group not found")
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

func (u *authorizationUsecase) RemoveGroupMember(ctx context.Context, groupID, userID string) error {
	return u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		g, err := u.groupRepo.GetByID(ctx, groupID)
		if err != nil {
			return err
		}
		if g == nil {
			return errors.New("group not found")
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
