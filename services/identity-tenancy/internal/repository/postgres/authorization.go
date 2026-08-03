package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/authorization"
)

// RoleRepository Postgres Implementation
type roleRepository struct {
	pool *pgxpool.Pool
}

func NewRoleRepository(pool *pgxpool.Pool) authorization.RoleRepository {
	return &roleRepository{pool: pool}
}

func (r *roleRepository) Create(ctx context.Context, role *authorization.Role) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := role.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if role.Version == 0 {
		role.Version = 1
	}

	query := `
		INSERT INTO "authorization".roles (id, tenant_id, name, description, version, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5, $6)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		role.ID,
		role.TenantID,
		role.Name,
		role.Description,
		role.Version,
		createdAt,
	).Scan(&role.ID, &role.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create role: %w", err)
	}

	return nil
}

func (r *roleRepository) GetByID(ctx context.Context, id string) (*authorization.Role, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, description, version, created_at
		FROM "authorization".roles
		WHERE id = $1::uuid
	`

	var role authorization.Role
	var idUUID, tenantUUID string
	err := db.QueryRow(ctx, query, id).Scan(
		&idUUID,
		&tenantUUID,
		&role.Name,
		&role.Description,
		&role.Version,
		&role.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get role by ID: %w", err)
	}
	role.ID = idUUID
	role.TenantID = tenantUUID

	return &role, nil
}

func (r *roleRepository) GetByName(ctx context.Context, tenantID, name string) (*authorization.Role, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, description, version, created_at
		FROM "authorization".roles
		WHERE tenant_id = $1::uuid AND LOWER(name) = LOWER($2)
	`

	var role authorization.Role
	var idUUID, tenantUUID string
	err := db.QueryRow(ctx, query, tenantID, name).Scan(
		&idUUID,
		&tenantUUID,
		&role.Name,
		&role.Description,
		&role.Version,
		&role.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get role by name: %w", err)
	}
	role.ID = idUUID
	role.TenantID = tenantUUID

	return &role, nil
}

func (r *roleRepository) List(ctx context.Context, tenantID string) ([]authorization.Role, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, description, version, created_at
		FROM "authorization".roles
		WHERE tenant_id = $1::uuid
		ORDER BY name
	`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list roles: %w", err)
	}
	defer rows.Close()

	var roles []authorization.Role
	for rows.Next() {
		var role authorization.Role
		var idUUID, tenantUUID string
		if err := rows.Scan(&idUUID, &tenantUUID, &role.Name, &role.Description, &role.Version, &role.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan role row: %w", err)
		}
		role.ID = idUUID
		role.TenantID = tenantUUID
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during roles row iteration: %w", err)
	}
	return roles, nil
}

func (r *roleRepository) AddMember(ctx context.Context, roleID, userID string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		INSERT INTO "authorization".role_members (role_id, user_id, joined_at)
		VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (role_id, user_id) DO NOTHING
	`

	_, err := db.Exec(ctx, query, roleID, userID, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("failed to add member to role: %w", err)
	}
	return nil
}

func (r *roleRepository) RemoveMember(ctx context.Context, roleID, userID string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		DELETE FROM "authorization".role_members
		WHERE role_id = $1::uuid AND user_id = $2::uuid
	`

	_, err := db.Exec(ctx, query, roleID, userID)
	if err != nil {
		return fmt.Errorf("failed to remove member from role: %w", err)
	}
	return nil
}

func (r *roleRepository) GetMembers(ctx context.Context, roleID string) ([]string, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT user_id
		FROM "authorization".role_members
		WHERE role_id = $1::uuid
	`

	rows, err := db.Query(ctx, query, roleID)
	if err != nil {
		return nil, fmt.Errorf("failed to query role members: %w", err)
	}
	defer rows.Close()

	var userIDs []string
	for rows.Next() {
		var uIDUUID string
		if err := rows.Scan(&uIDUUID); err != nil {
			return nil, fmt.Errorf("failed to scan role member row: %w", err)
		}
		userIDs = append(userIDs, uIDUUID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during role members iteration: %w", err)
	}
	return userIDs, nil
}

func (r *roleRepository) GetUserRoleIDs(ctx context.Context, userID string) ([]string, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT role_id
		FROM "authorization".role_members
		WHERE user_id = $1::uuid
	`

	rows, err := db.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query user role IDs: %w", err)
	}
	defer rows.Close()

	var roleIDs []string
	for rows.Next() {
		var rIDUUID string
		if err := rows.Scan(&rIDUUID); err != nil {
			return nil, fmt.Errorf("failed to scan user role membership row: %w", err)
		}
		roleIDs = append(roleIDs, rIDUUID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during user role memberships iteration: %w", err)
	}
	return roleIDs, nil
}

// PermissionRepository Postgres Implementation
type permissionRepository struct {
	pool *pgxpool.Pool
}

func NewPermissionRepository(pool *pgxpool.Pool) authorization.PermissionRepository {
	return &permissionRepository{pool: pool}
}

func (r *permissionRepository) Create(ctx context.Context, perm *authorization.Permission) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := perm.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	query := `
		INSERT INTO "authorization".permissions (id, name, action, resource_pattern, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2, $3, $4, $5)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		perm.ID,
		perm.Name,
		perm.Action,
		perm.ResourcePattern,
		createdAt,
	).Scan(&perm.ID, &perm.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create permission: %w", err)
	}

	return nil
}

func (r *permissionRepository) GetByAction(ctx context.Context, action string) (*authorization.Permission, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, name, action, resource_pattern, created_at
		FROM "authorization".permissions
		WHERE LOWER(action) = LOWER($1)
	`

	var perm authorization.Permission
	var idUUID string
	err := db.QueryRow(ctx, query, action).Scan(
		&idUUID,
		&perm.Name,
		&perm.Action,
		&perm.ResourcePattern,
		&perm.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get permission by action: %w", err)
	}
	perm.ID = idUUID

	return &perm, nil
}

func (r *permissionRepository) List(ctx context.Context) ([]authorization.Permission, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, name, action, resource_pattern, group_label, description, created_at
		FROM "authorization".permissions
		ORDER BY group_label, action
	`

	rows, err := db.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list permissions: %w", err)
	}
	defer rows.Close()

	var perms []authorization.Permission
	for rows.Next() {
		var perm authorization.Permission
		var idUUID string
		if err := rows.Scan(&idUUID, &perm.Name, &perm.Action, &perm.ResourcePattern, &perm.GroupLabel, &perm.Description, &perm.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan permission row: %w", err)
		}
		perm.ID = idUUID
		perms = append(perms, perm)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate permission rows: %w", err)
	}

	return perms, nil
}

// AccessPolicyRepository Postgres Implementation
type accessPolicyRepository struct {
	pool *pgxpool.Pool
}

func NewAccessPolicyRepository(pool *pgxpool.Pool) authorization.AccessPolicyRepository {
	return &accessPolicyRepository{pool: pool}
}

// Lock must be called from within an active transaction (see
// TxManager.WithinTransaction) — pg_advisory_xact_lock is auto-released on
// commit/rollback, so calling it outside a transaction would leak the lock
// for the remainder of the pooled connection's lifetime.
func (r *accessPolicyRepository) Lock(ctx context.Context, tenantID, subjectType, subjectID string) error {
	db := GetQueryer(ctx, r.pool)
	key := tenantID + ":" + subjectType + ":" + subjectID
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, key); err != nil {
		return fmt.Errorf("failed to acquire access policy lock: %w", err)
	}
	return nil
}

func (r *accessPolicyRepository) Create(ctx context.Context, policy *authorization.AccessPolicy) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := policy.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if policy.Version == 0 {
		policy.Version = 1
	}

	rulesJSON, err := json.Marshal(policy.Rules)
	if err != nil {
		return fmt.Errorf("failed to marshal policy rules: %w", err)
	}

	query := `
		INSERT INTO "authorization".access_policies (id, tenant_id, name, subject_type, subject_id, rules_json, signature, version, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5::uuid, $6::jsonb, $7, $8, $9)
		RETURNING id, created_at
	`

	err = db.QueryRow(ctx, query,
		policy.ID,
		policy.TenantID,
		policy.Name,
		policy.SubjectType,
		policy.SubjectID,
		rulesJSON,
		policy.Signature,
		policy.Version,
		createdAt,
	).Scan(&policy.ID, &policy.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create access policy: %w", err)
	}

	return nil
}

func (r *accessPolicyRepository) GetByID(ctx context.Context, id string) (*authorization.AccessPolicy, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, subject_type, subject_id, rules_json, signature, version, created_at
		FROM "authorization".access_policies
		WHERE id = $1::uuid
	`

	var policy authorization.AccessPolicy
	var idUUID, tenantUUID, subjectUUID string
	var rulesRaw []byte

	err := db.QueryRow(ctx, query, id).Scan(
		&idUUID,
		&tenantUUID,
		&policy.Name,
		&policy.SubjectType,
		&subjectUUID,
		&rulesRaw,
		&policy.Signature,
		&policy.Version,
		&policy.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get access policy by ID: %w", err)
	}
	policy.ID = idUUID
	policy.TenantID = tenantUUID
	policy.SubjectID = subjectUUID

	err = json.Unmarshal(rulesRaw, &policy.Rules)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal policy rules from database: %w", err)
	}

	return &policy, nil
}

func (r *accessPolicyRepository) GetBySubject(ctx context.Context, tenantID, subjectType, subjectID string) ([]authorization.AccessPolicy, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, subject_type, subject_id, rules_json, signature, version, created_at
		FROM "authorization".access_policies
		WHERE tenant_id = $1::uuid AND subject_type = $2 AND subject_id = $3::uuid
	`

	rows, err := db.Query(ctx, query, tenantID, subjectType, subjectID)
	if err != nil {
		return nil, fmt.Errorf("failed to query access policies by subject: %w", err)
	}
	defer rows.Close()

	var policies []authorization.AccessPolicy
	for rows.Next() {
		var p authorization.AccessPolicy
		var idUUID, tenantUUID, subjectUUID string
		var rulesRaw []byte

		err := rows.Scan(
			&idUUID,
			&tenantUUID,
			&p.Name,
			&p.SubjectType,
			&subjectUUID,
			&rulesRaw,
			&p.Signature,
			&p.Version,
			&p.CreatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan access policy row: %w", err)
		}
		p.ID = idUUID
		p.TenantID = tenantUUID
		p.SubjectID = subjectUUID

		err = json.Unmarshal(rulesRaw, &p.Rules)
		if err != nil {
			return nil, fmt.Errorf("failed to unmarshal policy rules row: %w", err)
		}

		policies = append(policies, p)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during access policies rows iteration: %w", err)
	}

	return policies, nil
}

func (r *accessPolicyRepository) Update(ctx context.Context, policy *authorization.AccessPolicy) error {
	db := GetQueryer(ctx, r.pool)

	currentVersion := policy.Version
	newVersion := currentVersion + 1

	rulesJSON, err := json.Marshal(policy.Rules)
	if err != nil {
		return fmt.Errorf("failed to marshal policy rules for update: %w", err)
	}

	query := `
		UPDATE "authorization".access_policies
		SET name = $1, subject_type = $2, subject_id = $3::uuid, rules_json = $4::jsonb, signature = $5, version = $6
		WHERE id = $7::uuid AND version = $8
	`

	cmd, err := db.Exec(ctx, query,
		policy.Name,
		policy.SubjectType,
		policy.SubjectID,
		rulesJSON,
		policy.Signature,
		newVersion,
		policy.ID,
		currentVersion,
	)
	if err != nil {
		return fmt.Errorf("failed to update access policy: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrConcurrencyConflict
	}

	policy.Version = newVersion
	return nil
}

// GroupRepository Postgres Implementation
type groupRepository struct {
	pool *pgxpool.Pool
}

func NewGroupRepository(pool *pgxpool.Pool) authorization.GroupRepository {
	return &groupRepository{pool: pool}
}

func (r *groupRepository) Create(ctx context.Context, group *authorization.Group) error {
	db := GetQueryer(ctx, r.pool)

	createdAt := group.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if group.Version == 0 {
		group.Version = 1
	}

	query := `
		INSERT INTO "authorization".groups (id, tenant_id, name, version, created_at)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4, $5)
		RETURNING id, created_at
	`

	err := db.QueryRow(ctx, query,
		group.ID,
		group.TenantID,
		group.Name,
		group.Version,
		createdAt,
	).Scan(&group.ID, &group.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to create group: %w", err)
	}

	return nil
}

func (r *groupRepository) GetByID(ctx context.Context, id string) (*authorization.Group, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, version, created_at
		FROM "authorization".groups
		WHERE id = $1::uuid
	`

	var group authorization.Group
	var idUUID, tenantUUID string
	err := db.QueryRow(ctx, query, id).Scan(
		&idUUID,
		&tenantUUID,
		&group.Name,
		&group.Version,
		&group.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get group by ID: %w", err)
	}
	group.ID = idUUID
	group.TenantID = tenantUUID

	return &group, nil
}

func (r *groupRepository) ListByTenant(ctx context.Context, tenantID string) ([]authorization.Group, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT id, tenant_id, name, version, created_at
		FROM "authorization".groups
		WHERE tenant_id = $1::uuid
		ORDER BY created_at DESC
	`

	rows, err := db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list groups: %w", err)
	}
	defer rows.Close()

	var groups []authorization.Group
	for rows.Next() {
		var g authorization.Group
		if err := rows.Scan(&g.ID, &g.TenantID, &g.Name, &g.Version, &g.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan group row: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate group rows: %w", err)
	}

	return groups, nil
}

func (r *groupRepository) GetMembers(ctx context.Context, groupID string) ([]string, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT user_id
		FROM "authorization".group_members
		WHERE group_id = $1::uuid
	`

	rows, err := db.Query(ctx, query, groupID)
	if err != nil {
		return nil, fmt.Errorf("failed to list group members: %w", err)
	}
	defer rows.Close()

	var userIDs []string
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			return nil, fmt.Errorf("failed to scan group member row: %w", err)
		}
		userIDs = append(userIDs, userID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate group member rows: %w", err)
	}

	return userIDs, nil
}

func (r *groupRepository) AddMember(ctx context.Context, groupID, userID string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		INSERT INTO "authorization".group_members (group_id, user_id, joined_at)
		VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (group_id, user_id) DO NOTHING
	`

	_, err := db.Exec(ctx, query, groupID, userID, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("failed to add member to group: %w", err)
	}

	return nil
}

func (r *groupRepository) RemoveMember(ctx context.Context, groupID, userID string) error {
	db := GetQueryer(ctx, r.pool)

	query := `
		DELETE FROM "authorization".group_members
		WHERE group_id = $1::uuid AND user_id = $2::uuid
	`

	_, err := db.Exec(ctx, query, groupID, userID)
	if err != nil {
		return fmt.Errorf("failed to remove member from group: %w", err)
	}

	return nil
}

func (r *groupRepository) GetUserGroupIDs(ctx context.Context, userID string) ([]string, error) {
	db := GetQueryer(ctx, r.pool)

	query := `
		SELECT group_id
		FROM "authorization".group_members
		WHERE user_id = $1::uuid
	`

	rows, err := db.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query user group IDs: %w", err)
	}
	defer rows.Close()

	var groupIDs []string
	for rows.Next() {
		var gIDUUID string
		err := rows.Scan(&gIDUUID)
		if err != nil {
			return nil, fmt.Errorf("failed to scan user group membership row: %w", err)
		}
		groupIDs = append(groupIDs, gIDUUID)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error during user group memberships iteration: %w", err)
	}

	return groupIDs, nil
}
