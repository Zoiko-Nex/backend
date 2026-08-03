package authorization

import (
	"context"
	"time"
)

type Role struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Version     int       `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
}

type Permission struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Action          string    `json:"action"`
	ResourcePattern string    `json:"resource_pattern"`
	GroupLabel      string    `json:"group_label"`
	Description     string    `json:"description"`
	CreatedAt       time.Time `json:"created_at"`
}

type PolicyRule struct {
	Effect          string `json:"effect"`
	ActionPattern   string `json:"action_pattern"`
	ResourcePattern string `json:"resource_pattern"`
	ConditionJSON   string `json:"condition_json"`
}

type AccessPolicy struct {
	ID              string       `json:"id"`
	TenantID        string       `json:"tenant_id"`
	Name            string       `json:"name"`
	SubjectType     string       `json:"subject_type"`
	SubjectID       string       `json:"subject_id"`
	Rules           []PolicyRule `json:"rules"`
	Signature       string       `json:"signature"`
	Version         int          `json:"version"`
	CreatedAt       time.Time    `json:"created_at"`
}

type Group struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

type RoleRepository interface {
	Create(ctx context.Context, role *Role) error
	GetByID(ctx context.Context, id string) (*Role, error)
	GetByName(ctx context.Context, tenantID, name string) (*Role, error)
	List(ctx context.Context, tenantID string) ([]Role, error)
	AddMember(ctx context.Context, roleID, userID string) error
	RemoveMember(ctx context.Context, roleID, userID string) error
	GetMembers(ctx context.Context, roleID string) ([]string, error)
	GetUserRoleIDs(ctx context.Context, userID string) ([]string, error)
}

type PermissionRepository interface {
	Create(ctx context.Context, perm *Permission) error
	GetByAction(ctx context.Context, action string) (*Permission, error)
	List(ctx context.Context) ([]Permission, error)
}

type AccessPolicyRepository interface {
	Create(ctx context.Context, policy *AccessPolicy) error
	GetByID(ctx context.Context, id string) (*AccessPolicy, error)
	GetBySubject(ctx context.Context, tenantID, subjectType, subjectID string) ([]AccessPolicy, error)
	Update(ctx context.Context, policy *AccessPolicy) error
	// Lock serializes concurrent callers for the same (tenantID, subjectType,
	// subjectID) for the duration of the caller's transaction. Used by
	// SetRolePermissions/SetGroupPermissions's "check if a policy already
	// exists, update it, else create one" upsert: without a lock between the
	// read and the write, two concurrent requests can both see "none exists"
	// and both create a policy for the same role/group, silently duplicating
	// (rather than replacing) its permission grant.
	Lock(ctx context.Context, tenantID, subjectType, subjectID string) error
}

type GroupRepository interface {
	Create(ctx context.Context, group *Group) error
	GetByID(ctx context.Context, id string) (*Group, error)
	ListByTenant(ctx context.Context, tenantID string) ([]Group, error)
	AddMember(ctx context.Context, groupID, userID string) error
	RemoveMember(ctx context.Context, groupID, userID string) error
	GetMembers(ctx context.Context, groupID string) ([]string, error)
	GetUserGroupIDs(ctx context.Context, userID string) ([]string, error)
}
