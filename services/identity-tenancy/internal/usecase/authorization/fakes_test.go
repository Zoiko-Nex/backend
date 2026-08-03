package authorization

import (
	"context"
	"errors"

	"zoikonex/identity-tenancy/internal/domain/audit"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	"zoikonex/identity-tenancy/internal/domain/user"
)

// fakeRoleRepo is an in-memory stand-in for authorization.RoleRepository.
type fakeRoleRepo struct {
	roles         map[string]*authorization.Role
	members       map[string][]string // roleID -> userIDs
	createErr     error
	getErr        error
	listErr       error
	addMemberErr  error
	removeMemErr  error
	getMembersErr error
	userRolesErr  error
}

func newFakeRoleRepo() *fakeRoleRepo {
	return &fakeRoleRepo{roles: map[string]*authorization.Role{}, members: map[string][]string{}}
}

func (f *fakeRoleRepo) Create(ctx context.Context, role *authorization.Role) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *role
	f.roles[role.ID] = &cp
	return nil
}

func (f *fakeRoleRepo) GetByID(ctx context.Context, id string) (*authorization.Role, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	r, ok := f.roles[id]
	if !ok {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (f *fakeRoleRepo) GetByName(ctx context.Context, tenantID, name string) (*authorization.Role, error) {
	for _, r := range f.roles {
		if r.TenantID == tenantID && r.Name == name {
			cp := *r
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeRoleRepo) List(ctx context.Context, tenantID string) ([]authorization.Role, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []authorization.Role
	for _, r := range f.roles {
		if r.TenantID == tenantID {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *fakeRoleRepo) AddMember(ctx context.Context, roleID, userID string) error {
	if f.addMemberErr != nil {
		return f.addMemberErr
	}
	f.members[roleID] = append(f.members[roleID], userID)
	return nil
}

func (f *fakeRoleRepo) RemoveMember(ctx context.Context, roleID, userID string) error {
	if f.removeMemErr != nil {
		return f.removeMemErr
	}
	var kept []string
	for _, id := range f.members[roleID] {
		if id != userID {
			kept = append(kept, id)
		}
	}
	f.members[roleID] = kept
	return nil
}

func (f *fakeRoleRepo) GetMembers(ctx context.Context, roleID string) ([]string, error) {
	if f.getMembersErr != nil {
		return nil, f.getMembersErr
	}
	return f.members[roleID], nil
}

func (f *fakeRoleRepo) GetUserRoleIDs(ctx context.Context, userID string) ([]string, error) {
	if f.userRolesErr != nil {
		return nil, f.userRolesErr
	}
	var roleIDs []string
	for roleID, members := range f.members {
		for _, m := range members {
			if m == userID {
				roleIDs = append(roleIDs, roleID)
			}
		}
	}
	return roleIDs, nil
}

// fakePermissionRepo is an in-memory stand-in for authorization.PermissionRepository.
type fakePermissionRepo struct {
	permsByAction map[string]*authorization.Permission
	createErr     error
}

func newFakePermissionRepo() *fakePermissionRepo {
	return &fakePermissionRepo{permsByAction: map[string]*authorization.Permission{}}
}

func (f *fakePermissionRepo) Create(ctx context.Context, perm *authorization.Permission) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *perm
	f.permsByAction[perm.Action] = &cp
	return nil
}

func (f *fakePermissionRepo) GetByAction(ctx context.Context, action string) (*authorization.Permission, error) {
	p, ok := f.permsByAction[action]
	if !ok {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (f *fakePermissionRepo) List(ctx context.Context) ([]authorization.Permission, error) {
	perms := make([]authorization.Permission, 0, len(f.permsByAction))
	for _, p := range f.permsByAction {
		perms = append(perms, *p)
	}
	return perms, nil
}

// fakeAccessPolicyRepo is an in-memory stand-in for authorization.AccessPolicyRepository.
type fakeAccessPolicyRepo struct {
	policies    map[string]*authorization.AccessPolicy
	createErr   error
	getErr      error
	getBySubErr error
	updateErr   error
}

func newFakeAccessPolicyRepo() *fakeAccessPolicyRepo {
	return &fakeAccessPolicyRepo{policies: map[string]*authorization.AccessPolicy{}}
}

func (f *fakeAccessPolicyRepo) Lock(ctx context.Context, tenantID, subjectType, subjectID string) error {
	return nil // no real concurrency in single-goroutine unit tests
}

func (f *fakeAccessPolicyRepo) Create(ctx context.Context, policy *authorization.AccessPolicy) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *policy
	f.policies[policy.ID] = &cp
	return nil
}

func (f *fakeAccessPolicyRepo) GetByID(ctx context.Context, id string) (*authorization.AccessPolicy, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	p, ok := f.policies[id]
	if !ok {
		return nil, nil
	}
	cp := *p
	return &cp, nil
}

func (f *fakeAccessPolicyRepo) GetBySubject(ctx context.Context, tenantID, subjectType, subjectID string) ([]authorization.AccessPolicy, error) {
	if f.getBySubErr != nil {
		return nil, f.getBySubErr
	}
	var out []authorization.AccessPolicy
	for _, p := range f.policies {
		if p.TenantID == tenantID && p.SubjectType == subjectType && p.SubjectID == subjectID {
			out = append(out, *p)
		}
	}
	return out, nil
}

func (f *fakeAccessPolicyRepo) Update(ctx context.Context, policy *authorization.AccessPolicy) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if _, ok := f.policies[policy.ID]; !ok {
		return errors.New("not found")
	}
	cp := *policy
	f.policies[policy.ID] = &cp
	return nil
}

// fakeGroupRepo is an in-memory stand-in for authorization.GroupRepository.
type fakeGroupRepo struct {
	groups        map[string]*authorization.Group
	members       map[string][]string // groupID -> userIDs
	createErr     error
	getErr        error
	addMemberErr  error
	removeMemErr  error
	userGroupsErr error
}

func newFakeGroupRepo() *fakeGroupRepo {
	return &fakeGroupRepo{groups: map[string]*authorization.Group{}, members: map[string][]string{}}
}

func (f *fakeGroupRepo) Create(ctx context.Context, group *authorization.Group) error {
	if f.createErr != nil {
		return f.createErr
	}
	cp := *group
	f.groups[group.ID] = &cp
	return nil
}

func (f *fakeGroupRepo) GetByID(ctx context.Context, id string) (*authorization.Group, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	g, ok := f.groups[id]
	if !ok {
		return nil, nil
	}
	cp := *g
	return &cp, nil
}

func (f *fakeGroupRepo) ListByTenant(ctx context.Context, tenantID string) ([]authorization.Group, error) {
	var out []authorization.Group
	for _, g := range f.groups {
		if g.TenantID == tenantID {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (f *fakeGroupRepo) GetMembers(ctx context.Context, groupID string) ([]string, error) {
	return f.members[groupID], nil
}

func (f *fakeGroupRepo) AddMember(ctx context.Context, groupID, userID string) error {
	if f.addMemberErr != nil {
		return f.addMemberErr
	}
	f.members[groupID] = append(f.members[groupID], userID)
	return nil
}

func (f *fakeGroupRepo) RemoveMember(ctx context.Context, groupID, userID string) error {
	if f.removeMemErr != nil {
		return f.removeMemErr
	}
	var kept []string
	for _, id := range f.members[groupID] {
		if id != userID {
			kept = append(kept, id)
		}
	}
	f.members[groupID] = kept
	return nil
}

func (f *fakeGroupRepo) GetUserGroupIDs(ctx context.Context, userID string) ([]string, error) {
	if f.userGroupsErr != nil {
		return nil, f.userGroupsErr
	}
	var groupIDs []string
	for groupID, members := range f.members {
		for _, m := range members {
			if m == userID {
				groupIDs = append(groupIDs, groupID)
			}
		}
	}
	return groupIDs, nil
}

// fakeUserRepo is a minimal in-memory stand-in for user.UserRepository,
// covering only what AddGroupMember's human-only check needs.
type fakeUserRepo struct {
	users  map[string]*user.User
	getErr error
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: map[string]*user.User{}}
}

func (f *fakeUserRepo) Create(ctx context.Context, u *user.User) error { return nil }
func (f *fakeUserRepo) GetByID(ctx context.Context, id string) (*user.User, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	u, ok := f.users[id]
	if !ok {
		return nil, nil
	}
	cp := *u
	return &cp, nil
}
func (f *fakeUserRepo) GetByEmail(ctx context.Context, tenantID, email string) (*user.User, error) {
	return nil, nil
}
func (f *fakeUserRepo) Update(ctx context.Context, u *user.User) error { return nil }

// fakeServiceAccountRepo is a minimal in-memory stand-in for
// user.ServiceAccountRepository, covering only what AddGroupMember's
// human-only check needs.
type fakeServiceAccountRepo struct {
	accounts map[string]*user.ServiceAccount
	getErr   error
}

func newFakeServiceAccountRepo() *fakeServiceAccountRepo {
	return &fakeServiceAccountRepo{accounts: map[string]*user.ServiceAccount{}}
}

func (f *fakeServiceAccountRepo) Create(ctx context.Context, sa *user.ServiceAccount) error {
	return nil
}
func (f *fakeServiceAccountRepo) GetByID(ctx context.Context, id string) (*user.ServiceAccount, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	sa, ok := f.accounts[id]
	if !ok {
		return nil, nil
	}
	cp := *sa
	return &cp, nil
}
func (f *fakeServiceAccountRepo) GetByName(ctx context.Context, tenantID, name string) (*user.ServiceAccount, error) {
	return nil, nil
}
func (f *fakeServiceAccountRepo) Update(ctx context.Context, sa *user.ServiceAccount) error {
	return nil
}
func (f *fakeServiceAccountRepo) IssueKey(ctx context.Context, key *user.APIKey) error { return nil }
func (f *fakeServiceAccountRepo) GetKeyByHash(ctx context.Context, hash string) (*user.APIKey, error) {
	return nil, nil
}
func (f *fakeServiceAccountRepo) GetKeyByPrefix(ctx context.Context, prefix string) (*user.APIKey, error) {
	return nil, nil
}
func (f *fakeServiceAccountRepo) UpdateKey(ctx context.Context, key *user.APIKey) error { return nil }
func (f *fakeServiceAccountRepo) RegisterClient(ctx context.Context, client *user.ClientCredential) error {
	return nil
}
func (f *fakeServiceAccountRepo) GetClientByID(ctx context.Context, clientID string) (*user.ClientCredential, error) {
	return nil, nil
}
func (f *fakeServiceAccountRepo) UpdateClient(ctx context.Context, client *user.ClientCredential) error {
	return nil
}

// fakeOutboxRepo is an in-memory stand-in for audit.OutboxRepository.
type fakeOutboxRepo struct {
	messages  []*audit.Outbox
	createErr error
}

func (f *fakeOutboxRepo) Create(ctx context.Context, msg *audit.Outbox) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeOutboxRepo) GetPending(ctx context.Context, limit int) ([]audit.Outbox, error) {
	return nil, nil
}

func (f *fakeOutboxRepo) MarkProcessed(ctx context.Context, id string) error {
	return nil
}

// fakeTxManager runs the given function inline, with no real transaction semantics.
type fakeTxManager struct{}

func (f *fakeTxManager) WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
